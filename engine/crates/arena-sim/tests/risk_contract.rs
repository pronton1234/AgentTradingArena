//! Validates the Rust risk gate against the shared golden vectors.
//!
//! `platform/internal/risk` runs the identical file through the Go
//! implementation. The two languages agreeing on this fixture is what stops the
//! live arena and the backtest from quietly enforcing different rules.

use arena_sim::risk::{self, ProposedOrder, RiskLimits, RiskState, RiskVerdict};
use serde_json::Value;

fn fixture() -> Value {
    let path = concat!(
        env!("CARGO_MANIFEST_DIR"),
        "/../../../schemas/fixtures/risk_vectors.json"
    );
    let raw = std::fs::read_to_string(path)
        .unwrap_or_else(|e| panic!("reading {path}: {e}"));
    serde_json::from_str(&raw).expect("risk_vectors.json is not valid JSON")
}

/// Apply a sparse override object onto a base object, field by field.
fn merge(base: &Value, over: Option<&Value>) -> Value {
    let mut out = base.clone();
    if let (Some(map), Some(over)) = (out.as_object_mut(), over.and_then(|v| v.as_object())) {
        for (k, v) in over {
            map.insert(k.clone(), v.clone());
        }
    }
    out
}

#[test]
fn every_golden_vector_produces_the_expected_verdict() {
    let f = fixture();
    let vectors = f["vectors"].as_array().expect("vectors array");
    assert!(!vectors.is_empty(), "fixture has no vectors");

    for v in vectors {
        let name = v["name"].as_str().unwrap_or("<unnamed>");
        let limits: RiskLimits =
            serde_json::from_value(merge(&f["default_limits"], v.get("limits")))
                .unwrap_or_else(|e| panic!("{name}: bad limits: {e}"));
        let state: RiskState = serde_json::from_value(merge(&f["default_state"], v.get("state")))
            .unwrap_or_else(|e| panic!("{name}: bad state: {e}"));
        let order: ProposedOrder =
            serde_json::from_value(merge(&f["default_order"], v.get("order")))
                .unwrap_or_else(|e| panic!("{name}: bad order: {e}"));

        let verdict = risk::check(&limits, &state, &order);
        let expected = v["expect"].as_str().expect("expect field");
        assert_eq!(
            verdict.code(),
            expected,
            "vector {name:?}: expected {expected}, got {verdict:?}"
        );

        if v["halt"].as_bool().unwrap_or(false) {
            assert!(
                matches!(verdict, RiskVerdict::Halt { .. }),
                "vector {name:?} should halt the agent, got {verdict:?}"
            );
        } else {
            assert!(
                !matches!(verdict, RiskVerdict::Halt { .. }),
                "vector {name:?} should not halt the agent, got {verdict:?}"
            );
        }
    }
}

#[test]
fn the_fixture_covers_every_rejection_code_the_implementation_can_emit() {
    // If someone adds a rule without adding a vector, the Go side would never
    // learn about it. This fails the build instead.
    let f = fixture();
    let covered: Vec<&str> = f["vectors"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|v| v["expect"].as_str())
        .collect();

    for code in [
        "halted",
        "max_drawdown",
        "symbol_not_allowed",
        "market_closed",
        "invalid_qty",
        "no_price",
        "invalid_limit",
        "price_collar",
        "order_rate",
        "order_notional",
        "short_not_allowed",
        "position_notional",
        "gross_exposure",
        "allow",
    ] {
        assert!(
            covered.contains(&code),
            "risk_vectors.json has no vector producing {code:?}"
        );
    }
}
