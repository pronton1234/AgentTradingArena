//! The Rust half of the cross-language contract test.
//!
//! `agents/tests/test_contract.py` parses the same two fixtures with
//! hand-written Pydantic models. Both sides passing is what lets four languages
//! share a wire format without a code generator.

use arena_sim::contract::{Action, DecisionRequest, DecisionResponse, Mode};

fn fixture(name: &str) -> String {
    let path = format!(
        "{}/../../../schemas/fixtures/{name}.json",
        env!("CARGO_MANIFEST_DIR")
    );
    std::fs::read_to_string(&path).unwrap_or_else(|e| panic!("reading {path}: {e}"))
}

#[test]
fn the_golden_request_parses() {
    let req: DecisionRequest =
        serde_json::from_str(&fixture("decision_request")).expect("decision_request.json");
    assert_eq!(req.agent_name, "momentum-opus");
    assert_eq!(req.mode, Mode::Live);
    assert_eq!(req.instruments.len(), 3);
    assert!(req.allow_llm);
    assert_eq!(req.config["model"], "claude-opus-5");
}

#[test]
fn history_and_technicals_keep_their_pair_encoding() {
    let req: DecisionRequest = serde_json::from_str(&fixture("decision_request")).unwrap();
    let btc = req
        .history
        .iter()
        .find(|(s, _)| s == "BTC-USD")
        .expect("BTC history");
    assert_eq!(btc.1.len(), 2);

    let tech = req
        .technicals
        .iter()
        .find(|(s, _)| s == "BTC-USD")
        .expect("BTC technicals");
    assert!((tech.1.rsi.unwrap() - 63.4).abs() < 1e-9);
}

#[test]
fn unformed_indicators_stay_none_rather_than_becoming_zero() {
    let req: DecisionRequest = serde_json::from_str(&fixture("decision_request")).unwrap();
    let aapl = req
        .technicals
        .iter()
        .find(|(s, _)| s == "AAPL")
        .expect("AAPL technicals");
    assert!(aapl.1.rsi.is_none());
    assert!(aapl.1.ema_fast.is_none());
    assert!(aapl.1.momentum.is_some());
}

#[test]
fn the_golden_response_parses_every_action_variant() {
    let resp: DecisionResponse =
        serde_json::from_str(&fixture("decision_response")).expect("decision_response.json");
    assert_eq!(resp.actions.len(), 4);
    assert!(matches!(resp.actions[0], Action::CancelOrder { order_id: 8812 }));
    assert!(matches!(resp.actions[1], Action::PlaceOrder { .. }));
    assert!(matches!(resp.actions[2], Action::WriteNote { .. }));
    assert!(matches!(resp.actions[3], Action::Hold));
    assert!(resp.reasoning.used_llm);
    assert_eq!(resp.reasoning.model.as_deref(), Some("claude-opus-5"));
}

#[test]
fn a_request_we_serialize_is_accepted_by_the_fixture_shape() {
    // Round-trip in the other direction: what we emit must parse back into the
    // same types, with no field silently dropped.
    let req: DecisionRequest = serde_json::from_str(&fixture("decision_request")).unwrap();
    let json = serde_json::to_string(&req).unwrap();
    let back: DecisionRequest = serde_json::from_str(&json).unwrap();
    assert_eq!(back.instruments.len(), req.instruments.len());
    assert_eq!(back.quotes.len(), req.quotes.len());
    assert_eq!(back.portfolio.positions.len(), req.portfolio.positions.len());
    assert_eq!(back.strategy_notes.len(), req.strategy_notes.len());
    assert_eq!(back.leaderboard.len(), req.leaderboard.len());
}

#[test]
fn a_closed_market_and_a_binary_instrument_both_survive_the_wire() {
    let req: DecisionRequest = serde_json::from_str(&fixture("decision_request")).unwrap();
    let aapl = req.instruments.iter().find(|i| i.symbol == "AAPL").unwrap();
    assert!(!aapl.is_open);

    let event = req
        .instruments
        .iter()
        .find(|i| i.settlement == "binary")
        .expect("an event contract");
    assert_eq!(event.venue, "KALSHI");
    assert!(event.expiry.is_some());
    assert!(event.event_title.as_deref().unwrap().contains("Will BTC"));
}
