//! Head-to-head duels.
//!
//! Two agents, one randomly chosen slice of history, and a winner. The ladder
//! is built on this, so three properties matter more than anything else about
//! it:
//!
//! **It is reproducible.** A duel decides an ELO change that becomes part of
//! someone's permanent record. Given the same seed and the same agents, it must
//! produce the same window, the same fills and the same winner — today and
//! after the next release. That is why the window is chosen with a PRNG written
//! out in full below rather than with `rand`, whose generators are explicitly
//! not guaranteed stable across versions.
//!
//! **Neither agent gets an easier ride.** Both trade the same bars, from the
//! same starting cash, under the same fill model, against the same benchmark.
//!
//! **Interference is the challenger's choice.** With it on, both agents are
//! registered in one engine and share an order book, so they can fill each
//! other's orders — a real edge for a market maker and a real hazard for
//! anything that telegraphs its intentions. With it off, each runs alone over
//! the identical window and cannot touch the other.
//!
//! Almost all of the work is `backtest::run`, which already registers every
//! agent in a single `SimEngine` and already reports agent-versus-agent fills.

use anyhow::{Result, bail};
use serde::{Deserialize, Serialize};

use arena_core::{AgentId, Ts};

use crate::agent::AgentClient;
use crate::backtest::{AgentSpec, BacktestConfig, Progress, SymbolSpec};
use crate::contract::{DecisionRequest, DecisionResponse};
use crate::data::{self, Interval};
use crate::fillmodel::FillModel;
use crate::indicators::IndicatorConfig;
use crate::report::AgentResult;

/// The longest a duel may run.
///
/// A year of daily bars, because a duel is watched as a replay and because
/// every bar is a decision from both agents. Beyond this the wait to see a
/// result stops being worth the extra evidence.
pub const MAX_WINDOW_BARS: usize = 252;

/// Consecutive failed decisions that forfeit the duel.
///
/// One is noise — a timeout under load, a sandbox host being replaced. Three in
/// a row is a broken agent, and continuing to ask it 200 more times wastes the
/// opponent's time and teaches the ladder nothing.
pub const STRIKE_LIMIT: u32 = 3;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct DuelConfig {
    pub duel_id: String,
    pub symbols: Vec<SymbolSpec>,
    pub interval: String,
    /// Everything random about a duel comes from here.
    pub seed: u64,
    /// Tradeable bars, excluding warm-up. Clamped to `MAX_WINDOW_BARS`.
    pub window_bars: usize,
    pub starting_cash: f64,
    /// Whether the two share an order book and can fill each other.
    pub interference: bool,
    pub challenger: AgentSpec,
    pub opponent: AgentSpec,
    pub fill_model: FillModel,
    pub warmup_bars: usize,
    pub llm_every_n: u64,
    pub history_window: usize,
    pub indicators: IndicatorConfig,
    pub agent_url: String,
    pub agent_timeout_ms: u64,
}

impl Default for DuelConfig {
    fn default() -> Self {
        let base = BacktestConfig::default();
        Self {
            duel_id: "duel".into(),
            symbols: Vec::new(),
            interval: "1d".into(),
            seed: 0,
            window_bars: MAX_WINDOW_BARS,
            starting_cash: base.starting_cash,
            interference: true,
            challenger: AgentSpec {
                agent_id: 1,
                name: "challenger".into(),
                strategy: "momentum".into(),
                config: serde_json::Value::Null,
                risk_limits: None,
                endpoint: None,
            },
            opponent: AgentSpec {
                agent_id: 2,
                name: "opponent".into(),
                strategy: "contrarian".into(),
                config: serde_json::Value::Null,
                risk_limits: None,
                endpoint: None,
            },
            fill_model: base.fill_model,
            warmup_bars: base.warmup_bars,
            llm_every_n: base.llm_every_n,
            history_window: base.history_window,
            indicators: base.indicators,
            agent_url: base.agent_url,
            agent_timeout_ms: base.agent_timeout_ms,
        }
    }
}

/// Which side won, from the challenger's point of view.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Outcome {
    ChallengerWins,
    OpponentWins,
    Draw,
}

impl Outcome {
    /// The challenger's score, in the units ELO expects.
    pub fn score(self) -> f64 {
        match self {
            Outcome::ChallengerWins => 1.0,
            Outcome::Draw => 0.5,
            Outcome::OpponentWins => 0.0,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DuelSide {
    pub result: AgentResult,
    /// True when this agent failed `STRIKE_LIMIT` decisions in a row and was
    /// dropped for the remainder.
    pub forfeited: bool,
    pub failed_decisions: u32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DuelResult {
    pub duel_id: String,
    pub seed: u64,
    pub symbols: Vec<String>,
    pub interval: String,
    pub from_ts: Ts,
    pub to_ts: Ts,
    pub bars: usize,
    pub starting_cash: f64,
    pub interference: bool,
    pub challenger: DuelSide,
    pub opponent: DuelSide,
    /// Buy-and-hold over the same window, so a duel where both agents lost
    /// money to a falling market reads as what it was.
    pub baseline: AgentResult,
    pub outcome: Outcome,
    /// Challenger's return minus the opponent's, in fractional terms.
    pub margin: f64,
    /// Fills where the two agents traded with each other. Zero by construction
    /// when interference is off.
    pub agent_vs_agent_fills: u32,
    pub elapsed_ms: f64,
}

/// Returns below this are treated as a draw.
///
/// Two agents that both held all week produced the same result, and calling
/// that a win for whichever happened to be a basis point ahead would make the
/// ladder a coin toss between passive strategies.
pub const DRAW_EPSILON: f64 = 0.0005;

// --- deterministic randomness ---------------------------------------------

/// SplitMix64.
///
/// Written out rather than pulled in because duel results are permanent: a
/// seed has to select the same window after a dependency upgrade, and `rand`
/// makes no such promise about its generators. Ten lines is a cheap price for
/// a reproducibility guarantee we control.
fn split_mix_64(state: &mut u64) -> u64 {
    *state = state.wrapping_add(0x9E37_79B9_7F4A_7C15);
    let mut z = *state;
    z = (z ^ (z >> 30)).wrapping_mul(0xBF58_476D_1CE4_E5B9);
    z = (z ^ (z >> 27)).wrapping_mul(0x94D0_49BB_1331_11EB);
    z ^ (z >> 31)
}

/// Choose the slice of history a duel is fought over.
///
/// Returns indices into the timeline: the first bar loaded (warm-up included)
/// and the last. Warm-up is inside the window because indicators must be warm
/// before either agent acts — starting both on a cold SMA would make the first
/// twenty decisions noise for both of them.
pub fn pick_window(total_bars: usize, window_bars: usize, warmup_bars: usize, seed: u64) -> Result<(usize, usize)> {
    let window = window_bars.clamp(1, MAX_WINDOW_BARS);
    let needed = warmup_bars + window;
    if total_bars < needed {
        bail!(
            "the history has {total_bars} bars but a duel needs {needed} \
             ({warmup_bars} to warm up and {window} to trade)"
        );
    }

    let span = total_bars - needed;
    let start = if span == 0 {
        0
    } else {
        let mut state = seed;
        // Discard one draw: SplitMix64's first output for a small seed is
        // correlated with the seed, and seeds 1, 2, 3 are exactly what a
        // sequence of duels produces.
        let _ = split_mix_64(&mut state);
        (split_mix_64(&mut state) % (span as u64 + 1)) as usize
    };
    Ok((start, start + needed - 1))
}

// --- forfeits --------------------------------------------------------------

/// Wraps an agent client and stops asking one that keeps failing.
///
/// A decorator rather than a change to the per-bar loop: the loop is shared
/// with backtests, where an agent that fails every bar is a diagnostic worth
/// keeping rather than a reason to stop.
pub struct ForfeitTracking<'a> {
    inner: &'a dyn AgentClient,
    state: std::sync::Mutex<std::collections::HashMap<AgentId, Strikes>>,
}

#[derive(Debug, Default, Clone, Copy)]
struct Strikes {
    consecutive: u32,
    total: u32,
    forfeited: bool,
}

impl<'a> ForfeitTracking<'a> {
    pub fn new(inner: &'a dyn AgentClient) -> Self {
        Self {
            inner,
            state: std::sync::Mutex::new(std::collections::HashMap::new()),
        }
    }

    pub fn report(&self, agent: AgentId) -> (bool, u32) {
        let state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        state
            .get(&agent)
            .map(|s| (s.forfeited, s.total))
            .unwrap_or((false, 0))
    }
}

impl AgentClient for ForfeitTracking<'_> {
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse {
        {
            let state = self.state.lock().unwrap_or_else(|e| e.into_inner());
            if state.get(&req.agent_id).is_some_and(|s| s.forfeited) {
                // Already out. Do not call it again — a broken agent that
                // times out costs the opponent real time on every remaining
                // bar.
                return forfeit_response();
            }
        }

        let response = self.inner.decide(req);

        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        let entry = state.entry(req.agent_id).or_default();
        if response.error.is_some() {
            entry.consecutive += 1;
            entry.total += 1;
            if entry.consecutive >= STRIKE_LIMIT {
                entry.forfeited = true;
            }
        } else {
            entry.consecutive = 0;
        }
        response
    }
}

fn forfeit_response() -> DecisionResponse {
    let mut response = DecisionResponse::default();
    response.reasoning.thesis = "forfeited".into();
    response.reasoning.explanation =
        format!("failed {STRIKE_LIMIT} decisions in a row and was dropped from this duel");
    response.reasoning.decided_by = "platform".into();
    response
}

// --- running ---------------------------------------------------------------

/// Fight one duel.
pub fn run(
    cfg: &DuelConfig,
    client: &dyn AgentClient,
    on_progress: &mut dyn FnMut(Progress),
) -> Result<DuelResult> {
    let started = std::time::Instant::now();
    if cfg.symbols.is_empty() {
        bail!("a duel needs at least one symbol");
    }
    if cfg.challenger.agent_id == cfg.opponent.agent_id {
        bail!("an agent cannot duel itself");
    }

    let interval = Interval::parse(&cfg.interval)?;
    let (from_ts, to_ts) = resolve_window(cfg, interval)?;

    let tracker = ForfeitTracking::new(client);

    let (challenger, opponent, baseline, a2a, bars) = if cfg.interference {
        // One engine, one order book. They can fill each other.
        let base = base_config(cfg, from_ts, to_ts, vec![cfg.challenger.clone(), cfg.opponent.clone()]);
        let result = crate::backtest::run(&base, &tracker, on_progress)?;

        let challenger = take_agent(&result.agents, cfg.challenger.agent_id)?;
        let opponent = take_agent(&result.agents, cfg.opponent.agent_id)?;
        let a2a = challenger.agent_vs_agent_fills + opponent.agent_vs_agent_fills;
        (challenger, opponent, result.baseline, a2a, result.bars)
    } else {
        // Two engines over the identical window. Neither can touch the other,
        // and neither one's market impact moves the price the other trades at.
        let mut quiet = |_: Progress| {};
        let a = crate::backtest::run(
            &base_config(cfg, from_ts, to_ts, vec![cfg.challenger.clone()]),
            &tracker,
            on_progress,
        )?;
        let b = crate::backtest::run(
            &base_config(cfg, from_ts, to_ts, vec![cfg.opponent.clone()]),
            &tracker,
            &mut quiet,
        )?;
        let challenger = take_agent(&a.agents, cfg.challenger.agent_id)?;
        let opponent = take_agent(&b.agents, cfg.opponent.agent_id)?;
        (challenger, opponent, a.baseline, 0, a.bars)
    };

    let (challenger_forfeited, challenger_failures) = tracker.report(cfg.challenger.agent_id);
    let (opponent_forfeited, opponent_failures) = tracker.report(cfg.opponent.agent_id);

    let outcome = decide_outcome(
        challenger.metrics.total_return,
        opponent.metrics.total_return,
        challenger_forfeited,
        opponent_forfeited,
    );

    Ok(DuelResult {
        duel_id: cfg.duel_id.clone(),
        seed: cfg.seed,
        symbols: cfg.symbols.iter().map(|s| s.symbol.clone()).collect(),
        interval: cfg.interval.clone(),
        from_ts,
        to_ts,
        bars,
        starting_cash: cfg.starting_cash,
        interference: cfg.interference,
        margin: challenger.metrics.total_return - opponent.metrics.total_return,
        challenger: DuelSide {
            result: challenger,
            forfeited: challenger_forfeited,
            failed_decisions: challenger_failures,
        },
        opponent: DuelSide {
            result: opponent,
            forfeited: opponent_forfeited,
            failed_decisions: opponent_failures,
        },
        baseline,
        outcome,
        agent_vs_agent_fills: a2a,
        elapsed_ms: started.elapsed().as_secs_f64() * 1000.0,
    })
}

/// Who won.
///
/// A forfeit loses regardless of the numbers. An agent that stopped answering
/// halfway through may still be showing a profit from the trades it made before
/// it broke, and rewarding that would make crashing a strategy.
pub fn decide_outcome(
    challenger_return: f64,
    opponent_return: f64,
    challenger_forfeited: bool,
    opponent_forfeited: bool,
) -> Outcome {
    match (challenger_forfeited, opponent_forfeited) {
        (true, true) => return Outcome::Draw,
        (true, false) => return Outcome::OpponentWins,
        (false, true) => return Outcome::ChallengerWins,
        (false, false) => {}
    }
    let margin = challenger_return - opponent_return;
    if margin.abs() < DRAW_EPSILON {
        Outcome::Draw
    } else if margin > 0.0 {
        Outcome::ChallengerWins
    } else {
        Outcome::OpponentWins
    }
}

fn resolve_window(cfg: &DuelConfig, interval: Interval) -> Result<(Ts, Ts)> {
    // The timeline is taken from the first symbol: a duel over several symbols
    // uses their shared calendar, and the engine already aligns them.
    let first = &cfg.symbols[0];
    let series = data::load_csv(&first.path, &first.symbol, interval)?;
    let bars = &series.bars;
    let (start, end) = pick_window(bars.len(), cfg.window_bars, cfg.warmup_bars, cfg.seed)?;
    Ok((bars[start].ts, bars[end].ts))
}

fn base_config(cfg: &DuelConfig, from: Ts, to: Ts, agents: Vec<AgentSpec>) -> BacktestConfig {
    BacktestConfig {
        session_id: cfg.duel_id.clone(),
        symbols: cfg.symbols.clone(),
        interval: cfg.interval.clone(),
        from: Some(from.to_string()),
        to: Some(to.to_string()),
        starting_cash: cfg.starting_cash,
        fill_model: cfg.fill_model,
        agents,
        warmup_bars: cfg.warmup_bars,
        llm_every_n: cfg.llm_every_n,
        history_window: cfg.history_window,
        indicators: cfg.indicators.clone(),
        agent_url: cfg.agent_url.clone(),
        agent_timeout_ms: cfg.agent_timeout_ms,
    }
}

fn take_agent(agents: &[AgentResult], id: AgentId) -> Result<AgentResult> {
    agents
        .iter()
        .find(|a| a.agent_id == id)
        .cloned()
        .ok_or_else(|| anyhow::anyhow!("agent {id} produced no result"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::agent::FnAgent;
    use crate::backtest::synthetic_series;
    use crate::contract::Action;
    use std::io::Write;
    use std::sync::atomic::{AtomicU32, Ordering};

    /// A CSV of synthetic daily bars, long enough for a full-length duel.
    ///
    /// `drift` varies the shape so a test that wants a rising market and one
    /// that wants a falling one are not both reading the same file.
    fn fixture(bars: usize, drift: f64) -> (tempdir::Dir, std::path::PathBuf) {
        let series = synthetic_series("BTC-USD", Interval::parse("1d").unwrap(), bars, 30_000.0, drift, 0.03);
        let dir = tempdir::Dir::new();
        let path = dir.path().join("BTC-USD.csv");
        let mut f = std::fs::File::create(&path).unwrap();
        writeln!(f, "Date,Open,High,Low,Close,Volume").unwrap();
        for b in &series.bars {
            let dt = chrono::DateTime::from_timestamp_nanos(b.ts);
            writeln!(
                f,
                "{},{},{},{},{},{}",
                dt.format("%Y-%m-%d %H:%M:%S"),
                b.open.to_f64(),
                b.high.to_f64(),
                b.low.to_f64(),
                b.close.to_f64(),
                b.volume.to_f64()
            )
            .unwrap();
        }
        (dir, path)
    }

    /// A request shaped like the engine's, for the decorator tests.
    fn request(agent_id: AgentId) -> DecisionRequest {
        let json = serde_json::json!({
            "session_id": "t", "agent_id": agent_id, "agent_name": "a",
            "strategy": "s", "mode": "backtest", "ts": 0, "tick": 0,
            "instruments": [], "quotes": [], "history": [], "technicals": [],
            "books": [], "portfolio": {"cash": 0.0, "equity": 0.0, "starting_cash": 0.0,
              "realized_pnl": 0.0, "unrealized_pnl": 0.0, "gross_exposure": 0.0,
              "net_exposure": 0.0, "fees_paid": 0.0, "positions": []},
            "open_orders": [], "recent_trades": [],
            "risk_limits": {"max_position_notional": 1.0, "max_gross_exposure": 1.0,
              "max_order_notional": 1.0, "max_orders_per_tick": 1, "max_drawdown_frac": 1.0,
              "price_collar_frac": 1.0, "allow_short": false, "allowed_symbols": ["BTC-USD"]},
            "public_trades": [], "leaderboard": [], "strategy_notes": [],
            "allow_llm": false, "config": {}
        });
        serde_json::from_value(json).expect("build a request")
    }

    fn config(path: &std::path::Path, seed: u64, interference: bool) -> DuelConfig {
        DuelConfig {
            duel_id: "test-duel".into(),
            symbols: vec![SymbolSpec {
                symbol: "BTC-USD".into(),
                path: path.to_path_buf(),
                class: "crypto".into(),
            }],
            seed,
            window_bars: 60,
            warmup_bars: 10,
            interference,
            llm_every_n: 0,
            ..Default::default()
        }
    }

    /// Buys on the first tradeable bar and then holds.
    fn buyer(qty: f64) -> impl Fn(&DecisionRequest) -> DecisionResponse + Send + Sync {
        let done = AtomicU32::new(0);
        move |req: &DecisionRequest| {
            let mut response = DecisionResponse::default();
            response.reasoning.thesis = "buying".into();
            if done.fetch_add(1, Ordering::SeqCst) == 0 {
                response.actions.push(Action::PlaceOrder {
                    symbol: req.risk_limits.allowed_symbols[0].clone(),
                    side: "buy".into(),
                    qty,
                    order_type: "market".into(),
                    limit_price: None,
                    tif: None,
                });
            }
            response
        }
    }

    // --- window selection --------------------------------------------------

    #[test]
    fn the_same_seed_always_picks_the_same_window() {
        // A duel decides an ELO change that becomes permanent. If the window
        // moved between runs, no result could ever be reproduced.
        for seed in [0u64, 1, 2, 7, 12345, u64::MAX] {
            let first = pick_window(1000, 60, 10, seed).unwrap();
            let second = pick_window(1000, 60, 10, seed).unwrap();
            assert_eq!(first, second, "seed {seed} picked two different windows");
        }
    }

    #[test]
    fn different_seeds_spread_across_the_history() {
        // Consecutive seeds are exactly what a run of duels produces, so they
        // must not all land in the same corner of the data.
        let starts: std::collections::HashSet<usize> =
            (0..200u64).map(|s| pick_window(1000, 60, 10, s).unwrap().0).collect();
        assert!(
            starts.len() > 150,
            "200 seeds produced only {} distinct windows",
            starts.len()
        );
        let max = starts.iter().copied().max().unwrap();
        let min = starts.iter().copied().min().unwrap();
        assert!(min < 100, "no seed picked an early window (min {min})");
        assert!(max > 800, "no seed picked a late window (max {max})");
    }

    #[test]
    fn a_window_always_fits_inside_the_history() {
        for seed in 0..500u64 {
            let (start, end) = pick_window(300, 60, 40, seed).unwrap();
            assert!(end < 300, "seed {seed} ran off the end at {end}");
            assert_eq!(end - start + 1, 100, "seed {seed} produced the wrong length");
        }
    }

    #[test]
    fn a_history_too_short_for_a_duel_is_refused_with_the_numbers() {
        let err = pick_window(50, 60, 40, 1).unwrap_err().to_string();
        assert!(err.contains("50"), "{err}");
        assert!(err.contains("100"), "{err}");
    }

    #[test]
    fn a_history_of_exactly_the_right_length_works() {
        let (start, end) = pick_window(100, 60, 40, 999).unwrap();
        assert_eq!((start, end), (0, 99));
    }

    #[test]
    fn the_window_is_capped_however_much_is_asked_for() {
        // A year of daily bars is the limit, because every bar is two decisions
        // and the result is watched as a replay.
        let (start, end) = pick_window(5000, 100_000, 40, 3).unwrap();
        assert_eq!(end - start + 1, MAX_WINDOW_BARS + 40);
    }

    // --- outcomes ----------------------------------------------------------

    #[test]
    fn the_better_return_wins() {
        assert_eq!(decide_outcome(0.10, 0.02, false, false), Outcome::ChallengerWins);
        assert_eq!(decide_outcome(0.02, 0.10, false, false), Outcome::OpponentWins);
    }

    #[test]
    fn losing_less_still_wins() {
        // Both lost money to a falling market. The one that lost less traded it
        // better, and the ladder should say so.
        assert_eq!(decide_outcome(-0.05, -0.20, false, false), Outcome::ChallengerWins);
    }

    #[test]
    fn two_agents_that_did_nothing_draw() {
        // Otherwise the ladder becomes a coin toss between passive strategies.
        assert_eq!(decide_outcome(0.0, 0.0, false, false), Outcome::Draw);
        assert_eq!(decide_outcome(0.0001, -0.0001, false, false), Outcome::Draw);
    }

    #[test]
    fn a_forfeit_loses_even_while_ahead() {
        // An agent that stopped answering halfway may still show a profit from
        // the trades it made before it broke. Rewarding that would make
        // crashing a strategy.
        assert_eq!(decide_outcome(0.50, -0.10, true, false), Outcome::OpponentWins);
        assert_eq!(decide_outcome(-0.10, 0.50, false, true), Outcome::ChallengerWins);
        assert_eq!(decide_outcome(0.50, 0.50, true, true), Outcome::Draw);
    }

    #[test]
    fn the_score_is_what_elo_expects() {
        assert_eq!(Outcome::ChallengerWins.score(), 1.0);
        assert_eq!(Outcome::Draw.score(), 0.5);
        assert_eq!(Outcome::OpponentWins.score(), 0.0);
    }

    // --- forfeits ----------------------------------------------------------

    #[test]
    fn three_failures_in_a_row_forfeit_and_the_agent_stops_being_asked() {
        let calls = AtomicU32::new(0);
        let always_fails = FnAgent(move |_: &DecisionRequest| {
            calls.fetch_add(1, Ordering::SeqCst);
            let mut r = DecisionResponse::default();
            r.error = Some("broken".into());
            r
        });
        let tracker = ForfeitTracking::new(&always_fails);

        let req = request(5);
        for _ in 0..10 {
            tracker.decide(&req);
        }

        let (forfeited, failures) = tracker.report(5);
        assert!(forfeited);
        // Asked three times, then dropped. A broken agent that times out costs
        // the opponent real time on every remaining bar.
        assert_eq!(failures, STRIKE_LIMIT);
    }

    #[test]
    fn a_success_clears_the_count() {
        let n = AtomicU32::new(0);
        let flaky = FnAgent(move |_: &DecisionRequest| {
            let i = n.fetch_add(1, Ordering::SeqCst);
            let mut r = DecisionResponse::default();
            // Fails twice, succeeds, then fails twice more: never three in a row.
            if i != 2 {
                r.error = Some("intermittent".into());
            }
            r
        });
        let tracker = ForfeitTracking::new(&flaky);
        let req = request(5);
        for _ in 0..5 {
            tracker.decide(&req);
        }
        let (forfeited, _) = tracker.report(5);
        assert!(!forfeited, "an intermittently failing agent was forfeited");
    }

    #[test]
    fn one_agent_forfeiting_does_not_forfeit_the_other() {
        let broken = FnAgent(|req: &DecisionRequest| {
            let mut r = DecisionResponse::default();
            if req.agent_id == 1 {
                r.error = Some("broken".into());
            }
            r
        });
        let tracker = ForfeitTracking::new(&broken);
        for id in [1u32, 2] {
            let req = request(id);
            for _ in 0..5 {
                tracker.decide(&req);
            }
        }
        assert!(tracker.report(1).0, "the broken agent should have forfeited");
        assert!(!tracker.report(2).0, "the working agent was forfeited too");
    }

    // --- running a whole duel ---------------------------------------------

    #[test]
    fn the_same_seed_produces_the_same_duel() {
        // The M4 requirement, and the reason any of this is trustworthy.
        let (_dir, path) = fixture(400, 0.0006);
        let cfg = config(&path, 4242, true);

        let run_once = || {
            let client = FnAgent(buyer(0.05));
            let mut quiet = |_: Progress| {};
            run(&cfg, &client, &mut quiet).unwrap()
        };
        let a = run_once();
        let b = run_once();

        assert_eq!(a.from_ts, b.from_ts);
        assert_eq!(a.to_ts, b.to_ts);
        assert_eq!(a.outcome, b.outcome);
        assert_eq!(
            a.challenger.result.final_equity, b.challenger.result.final_equity,
            "the same seed produced different equity"
        );
        assert_eq!(a.opponent.result.final_equity, b.opponent.result.final_equity);
    }

    #[test]
    fn a_different_seed_produces_a_different_window() {
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(buyer(0.05));
        let mut quiet = |_: Progress| {};

        let a = run(&config(&path, 1, true), &client, &mut quiet).unwrap();
        let b = run(&config(&path, 900, true), &client, &mut quiet).unwrap();
        assert_ne!(a.from_ts, b.from_ts, "two seeds picked the same window");
    }

    #[test]
    fn both_agents_trade_the_same_bars() {
        // Neither side gets an easier ride.
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(buyer(0.05));
        let mut quiet = |_: Progress| {};
        let result = run(&config(&path, 77, true), &client, &mut quiet).unwrap();

        assert_eq!(
            result.challenger.result.equity_curve.len(),
            result.opponent.result.equity_curve.len()
        );
        assert_eq!(result.challenger.result.starting_cash, result.opponent.result.starting_cash);
    }

    /// A maker and a taker.
    ///
    /// Agent 1 rests a limit buy inside the spread, which is exactly what a
    /// market maker does; agent 2 sells at market and hits it. Two market
    /// orders would not do — agents act in sequence within a tick, so the first
    /// one's order is matched against seeded liquidity before the second has
    /// even been asked.
    fn maker_and_taker() -> impl Fn(&DecisionRequest) -> DecisionResponse + Send + Sync {
        move |req: &DecisionRequest| {
            let mut r = DecisionResponse::default();
            r.reasoning.thesis = "crossing".into();
            let Some(quote) = req.quotes.first() else {
                return r;
            };
            if req.tick <= 2 {
                return r;
            }
            let (side, order_type, limit_price) = if req.agent_id == 1 {
                // Inside the spread, so it rests at the top of the book rather
                // than crossing the seeded ask.
                ("buy", "limit", Some((quote.bid + quote.ask) / 2.0))
            } else {
                ("sell", "market", None)
            };
            r.actions.push(Action::PlaceOrder {
                symbol: quote.symbol.clone(),
                side: side.into(),
                qty: 0.02,
                order_type: order_type.into(),
                limit_price,
                tif: None,
            });
            r
        }
    }

    #[test]
    fn with_interference_on_the_agents_can_fill_each_other() {
        // The point of a shared book. A market maker's whole edge is being on
        // the other side of somebody, and a duel that quietly isolated them
        // would be measuring a different game.
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(maker_and_taker());
        let mut quiet = |_: Progress| {};
        let shared = run(&config(&path, 31, true), &client, &mut quiet).unwrap();

        assert!(
            shared.agent_vs_agent_fills > 0,
            "a buyer and a seller in one book never traded with each other"
        );
    }

    #[test]
    fn the_same_agents_isolated_never_fill_each_other() {
        // Same seed, same agents, same window: only the book differs.
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(maker_and_taker());
        let mut quiet = |_: Progress| {};
        let isolated = run(&config(&path, 31, false), &client, &mut quiet).unwrap();

        assert_eq!(isolated.agent_vs_agent_fills, 0);
        assert!(!isolated.interference);
    }

    #[test]
    fn with_interference_off_the_agents_cannot_fill_each_other() {
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(buyer(2.0));
        let mut quiet = |_: Progress| {};

        let isolated = run(&config(&path, 31, false), &client, &mut quiet).unwrap();
        assert_eq!(
            isolated.agent_vs_agent_fills, 0,
            "agents traded with each other in an isolated duel"
        );
    }

    #[test]
    fn an_agent_that_never_answers_forfeits_the_duel() {
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(|req: &DecisionRequest| {
            let mut r = DecisionResponse::default();
            if req.agent_id == 1 {
                r.error = Some("sandbox unavailable".into());
            } else {
                r.reasoning.thesis = "holding".into();
            }
            r
        });
        let mut quiet = |_: Progress| {};
        let result = run(&config(&path, 5, true), &client, &mut quiet).unwrap();

        assert!(result.challenger.forfeited);
        assert!(!result.opponent.forfeited);
        assert_eq!(result.outcome, Outcome::OpponentWins);
    }

    #[test]
    fn an_agent_cannot_duel_itself() {
        let (_dir, path) = fixture(400, 0.0006);
        let mut cfg = config(&path, 1, true);
        cfg.opponent.agent_id = cfg.challenger.agent_id;
        let client = FnAgent(buyer(0.05));
        let mut quiet = |_: Progress| {};
        assert!(run(&cfg, &client, &mut quiet).is_err());
    }

    #[test]
    fn a_duel_needs_a_symbol() {
        let mut cfg = DuelConfig::default();
        cfg.symbols.clear();
        let client = FnAgent(buyer(0.05));
        let mut quiet = |_: Progress| {};
        assert!(run(&cfg, &client, &mut quiet).is_err());
    }

    #[test]
    fn the_margin_matches_the_reported_returns() {
        let (_dir, path) = fixture(400, 0.0006);
        // Only the challenger buys; the opponent sits out.
        let client = FnAgent(|req: &DecisionRequest| {
            let mut r = DecisionResponse::default();
            r.reasoning.thesis = "t".into();
            if req.agent_id == 1 && req.tick == 12 {
                r.actions.push(Action::PlaceOrder {
                    symbol: req.risk_limits.allowed_symbols[0].clone(),
                    side: "buy".into(),
                    qty: 0.05,
                    order_type: "market".into(),
                    limit_price: None,
                    tif: None,
                });
            }
            r
        });
        let mut quiet = |_: Progress| {};
        let result = run(&config(&path, 5, true), &client, &mut quiet).unwrap();

        let expected =
            result.challenger.result.metrics.total_return - result.opponent.result.metrics.total_return;
        assert!((result.margin - expected).abs() < 1e-12);
    }

    #[test]
    fn a_duel_reports_a_baseline_so_a_bad_market_is_visible() {
        // Two agents that both lost money to a falling market should read as
        // what it was, not as two bad strategies.
        let (_dir, path) = fixture(400, 0.0006);
        let client = FnAgent(buyer(0.05));
        let mut quiet = |_: Progress| {};
        let result = run(&config(&path, 5, true), &client, &mut quiet).unwrap();
        assert!(result.baseline.equity_curve.len() > 1);
    }

    /// A temporary directory that cleans itself up.
    mod tempdir {
        use std::path::{Path, PathBuf};
        use std::sync::atomic::{AtomicU32, Ordering};

        static SEQ: AtomicU32 = AtomicU32::new(0);

        pub struct Dir(PathBuf);

        impl Dir {
            pub fn new() -> Self {
                // A sequence number as well as the pid: these tests run in
                // parallel threads within one process, and two of them sharing
                // a directory would share a fixture file.
                let path = std::env::temp_dir().join(format!(
                    "arena-duel-{}-{}",
                    std::process::id(),
                    SEQ.fetch_add(1, Ordering::SeqCst)
                ));
                std::fs::create_dir_all(&path).expect("create temp dir");
                Self(path)
            }
            pub fn path(&self) -> &Path {
                &self.0
            }
        }

        impl Drop for Dir {
            fn drop(&mut self) {
                let _ = std::fs::remove_dir_all(&self.0);
            }
        }
    }
}
