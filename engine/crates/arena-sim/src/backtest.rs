//! The backtest driver.
//!
//! Replays historical bars through the shared [`SimEngine`], asking each agent
//! for a decision at every step and enforcing the same risk rules the live
//! arena applies. The buy-and-hold baseline runs through the identical fill
//! model, so "the strategy beat buy-and-hold" is a claim about the strategy and
//! not about the two being measured differently.

use crate::agent::AgentClient;
use crate::contract::{Action, DecisionResponse, Mode, StrategyNote};
use crate::data::{self, DataSet, Interval, Series};
use crate::engine::{EngineConfig, SimEngine};
use crate::fillmodel::FillModel;
use crate::indicators::IndicatorConfig;
use crate::report::*;
use crate::risk::{self, ProposedOrder, RiskLimits, RiskState, RiskVerdict};
use crate::snapshot::{self, AgentContext, BundleLimits, MarketWindow};
use anyhow::{bail, Context, Result};
use arena_core::{AgentId, AssetClass, Instrument, Notional, Price, Qty, Ts};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::path::PathBuf;
use std::time::Instant;

/// The agent id reserved for the buy-and-hold benchmark.
const BASELINE_AGENT: AgentId = 9_999;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SymbolSpec {
    pub symbol: String,
    /// CSV file of OHLCV bars.
    pub path: PathBuf,
    #[serde(default = "default_class")]
    pub class: String,
}

fn default_class() -> String {
    "crypto".into()
}

impl SymbolSpec {
    fn asset_class(&self) -> AssetClass {
        match self.class.to_ascii_lowercase().as_str() {
            "equity" | "stock" => AssetClass::Equity,
            "event" | "prediction" => AssetClass::Event,
            "future" | "futures" => AssetClass::Future,
            _ => AssetClass::Crypto,
        }
    }

    fn instrument(&self, id: u32) -> Instrument {
        match self.asset_class() {
            AssetClass::Equity => Instrument::equity(id, &self.symbol),
            AssetClass::Event => Instrument::event(id, &self.symbol, 0),
            AssetClass::Future | AssetClass::Crypto => {
                Instrument::crypto(id, &self.symbol, "BACKTEST", 0.01, 0.00000001)
            }
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AgentSpec {
    pub agent_id: AgentId,
    pub name: String,
    /// Which LangGraph graph to run: momentum, contrarian, market_maker, ...
    pub strategy: String,
    #[serde(default)]
    pub config: serde_json::Value,
    #[serde(default)]
    pub risk_limits: Option<RiskLimits>,
    /// Where this particular agent is served, when it is not the job's default.
    ///
    /// A duel routinely puts a built-in strategy from the Python service on one
    /// side and somebody's sandboxed code on the other, so the endpoint has to
    /// be a property of the agent rather than of the job.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub endpoint: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct BacktestConfig {
    pub session_id: String,
    pub symbols: Vec<SymbolSpec>,
    pub interval: String,
    /// Inclusive bounds, RFC3339 dates or nanosecond timestamps.
    pub from: Option<String>,
    pub to: Option<String>,
    pub starting_cash: f64,
    pub fill_model: FillModel,
    pub agents: Vec<AgentSpec>,
    /// Bars to accumulate before agents are allowed to act, so indicators are
    /// warm. Acting on a half-formed SMA is not a strategy, it is noise.
    pub warmup_bars: usize,
    /// Let the agent spend an LLM call every N decisions. 0 disables LLM calls
    /// entirely; 1 calls on every bar. The default keeps a multi-year hourly
    /// backtest affordable while still exercising the LLM path.
    pub llm_every_n: u64,
    pub history_window: usize,
    pub indicators: IndicatorConfig,
    /// URL of the agent service. Ignored when an in-process client is supplied.
    pub agent_url: String,
    pub agent_timeout_ms: u64,
}

impl Default for BacktestConfig {
    fn default() -> Self {
        Self {
            session_id: "backtest".into(),
            symbols: Vec::new(),
            interval: "1d".into(),
            from: None,
            to: None,
            starting_cash: 100_000.0,
            fill_model: FillModel::default(),
            agents: Vec::new(),
            warmup_bars: 40,
            llm_every_n: 20,
            history_window: 400,
            indicators: IndicatorConfig::default(),
            agent_url: "http://127.0.0.1:8100".into(),
            agent_timeout_ms: 15_000,
        }
    }
}

/// Progress emitted as the replay runs, so a long backtest is not a black box.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "event", rename_all = "snake_case")]
pub enum Progress {
    Started {
        session_id: String,
        bars: usize,
        symbols: Vec<String>,
    },
    Tick {
        tick: u64,
        bars: usize,
        ts: Ts,
        /// 0.0 to 1.0.
        fraction: f64,
    },
    AgentHalted {
        agent_id: AgentId,
        agent_name: String,
        reason: String,
    },
    Finished {
        elapsed_ms: f64,
    },
}

/// Parse a bound that may be an RFC3339 date or a raw nanosecond timestamp.
fn parse_bound(s: &str) -> Result<Ts> {
    if let Ok(n) = s.parse::<i64>() {
        return Ok(n);
    }
    if let Ok(d) = chrono::NaiveDate::parse_from_str(s, "%Y-%m-%d") {
        return Ok(chrono::TimeZone::from_utc_datetime(
            &chrono::Utc,
            &d.and_hms_opt(0, 0, 0).unwrap(),
        )
        .timestamp_nanos_opt()
        .unwrap_or(0));
    }
    let dt = chrono::DateTime::parse_from_rfc3339(s)
        .with_context(|| format!("cannot parse date bound {s:?}"))?;
    Ok(dt.timestamp_nanos_opt().unwrap_or(0))
}

/// Mutable per-agent bookkeeping for the duration of a run.
struct AgentRuntime {
    spec: AgentSpec,
    limits: RiskLimits,
    peak_equity: f64,
    halted: bool,
    notes: Vec<StrategyNote>,
    reasoning: Vec<ReasoningEvent>,
    rejections: HashMap<String, u32>,
    llm_calls: u32,
    curve: Vec<(Ts, f64, f64, f64)>,
}

pub fn run(
    cfg: &BacktestConfig,
    client: &dyn AgentClient,
    on_progress: &mut dyn FnMut(Progress),
) -> Result<BacktestResult> {
    let started = Instant::now();
    if cfg.symbols.is_empty() {
        bail!("no symbols configured");
    }
    if cfg.agents.is_empty() {
        bail!("no agents configured");
    }

    let interval = Interval::parse(&cfg.interval)?;
    let from = cfg.from.as_deref().map(parse_bound).transpose()?;
    let to = cfg.to.as_deref().map(parse_bound).transpose()?;

    // --- load data ---------------------------------------------------------
    let mut dataset = DataSet::default();
    let mut instruments = Vec::new();
    for (i, spec) in cfg.symbols.iter().enumerate() {
        let series = data::load_csv(&spec.path, &spec.symbol, interval)?
            .slice_range(from, to);
        if series.bars.is_empty() {
            bail!(
                "{} has no bars in the requested range",
                spec.symbol
            );
        }
        dataset.insert(series);
        instruments.push(spec.instrument(i as u32 + 1));
    }

    let timeline = dataset.timeline();
    let symbols: Vec<String> = cfg.symbols.iter().map(|s| s.symbol.clone()).collect();
    on_progress(Progress::Started {
        session_id: cfg.session_id.clone(),
        bars: timeline.len(),
        symbols: symbols.clone(),
    });

    // Crypto trades every day of the year; equities do not. Using the wrong
    // annualisation factor inflates Sharpe by ~20%, which is more than most
    // strategies' entire edge.
    let all_crypto = cfg
        .symbols
        .iter()
        .all(|s| matches!(s.asset_class(), AssetClass::Crypto));
    let periods_per_year = interval.periods_per_year(all_crypto);

    // Tell the fill model what an interval is. Without this it measures an
    // annualised volatility against one bar's volume and overstates impact by
    // roughly the square root of this number.
    let mut fill_model = cfg.fill_model;
    fill_model.periods_per_year = periods_per_year;

    let engine_cfg = EngineConfig {
        mode: Mode::Backtest,
        fill_params: fill_model,
        enforce_cash: true,
        ..Default::default()
    };

    let mut engine = SimEngine::new(instruments.clone(), engine_cfg);
    let starting = Notional::from_f64(cfg.starting_cash);

    let mut runtimes: Vec<AgentRuntime> = cfg
        .agents
        .iter()
        .map(|spec| {
            engine.register_agent(spec.agent_id, starting);
            let limits = spec.risk_limits.clone().unwrap_or_else(|| {
                let v = snapshot::default_risk_limits(starting, symbols.clone());
                RiskLimits {
                    max_position_notional: v.max_position_notional,
                    max_gross_exposure: v.max_gross_exposure,
                    max_order_notional: v.max_order_notional,
                    max_orders_per_tick: v.max_orders_per_tick,
                    max_drawdown_frac: v.max_drawdown_frac,
                    price_collar_frac: v.price_collar_frac,
                    allow_short: v.allow_short,
                    allowed_symbols: v.allowed_symbols,
                }
            });
            AgentRuntime {
                spec: spec.clone(),
                limits,
                peak_equity: cfg.starting_cash,
                halted: false,
                notes: Vec::new(),
                reasoning: Vec::new(),
                rejections: HashMap::new(),
                llm_calls: 0,
                curve: Vec::new(),
            }
        })
        .collect();

    let mut window = MarketWindow::new(cfg.history_window);
    let bundle_limits = BundleLimits {
        history_bars: cfg.history_window.min(300),
        ..Default::default()
    };
    let half_spread = cfg.fill_model.half_spread_bps / 10_000.0;

    // Index each series by timestamp once, rather than scanning per step.
    let bar_index: HashMap<String, HashMap<Ts, data::Bar>> = dataset
        .series
        .iter()
        .map(|(sym, s)| {
            (
                sym.clone(),
                s.bars.iter().map(|b| (b.ts, *b)).collect::<HashMap<_, _>>(),
            )
        })
        .collect();

    let mut tick: u64 = 0;
    let mut bars_seen = 0usize;

    for (step, ts) in timeline.iter().copied().enumerate() {
        // --- advance the market ------------------------------------------
        let mut any_bar = false;
        for inst in &instruments {
            let Some(bar) = bar_index.get(&inst.symbol).and_then(|m| m.get(&ts)) else {
                continue;
            };
            any_bar = true;
            window.push(inst.id, *bar);
            let close = bar.close.to_f64();
            engine.update_market(
                inst.id,
                ts,
                Price::from_f64(close * (1.0 - half_spread)),
                Price::from_f64(close * (1.0 + half_spread)),
                bar.close,
                bar.volume,
                true,
            );
        }
        engine.set_ts(ts);
        if any_bar {
            bars_seen += 1;
        }

        // --- let the agents act ------------------------------------------
        if bars_seen > cfg.warmup_bars {
            let allow_llm = cfg.llm_every_n > 0 && tick % cfg.llm_every_n == 0;
            let leaderboard = build_leaderboard(&engine, &runtimes, cfg.starting_cash);

            let marks = engine.marks();
            for rt in runtimes.iter_mut() {
                if rt.halted {
                    continue;
                }

                // Evaluate the kill-switch before asking for a decision. An
                // agent past its drawdown limit is halted whether or not it
                // would have traded this tick.
                let equity = engine
                    .portfolio(rt.spec.agent_id)
                    .map(|p| p.equity(&marks).to_f64())
                    .unwrap_or(0.0);
                let dd_state = RiskState {
                    equity,
                    peak_equity: rt.peak_equity,
                    gross_exposure: 0.0,
                    position_qty: 0.0,
                    orders_this_tick: 0,
                    halted: false,
                };
                if let Some(verdict) = risk::check_drawdown(&rt.limits, &dd_state) {
                    let detail = verdict.detail();
                    rt.halted = true;
                    engine.halt_agent(rt.spec.agent_id);
                    *rt.rejections.entry("max_drawdown".into()).or_default() += 1;
                    rt.reasoning.push(ReasoningEvent {
                        ts,
                        tick,
                        agent_id: rt.spec.agent_id,
                        agent_name: rt.spec.name.clone(),
                        thesis: "halted".into(),
                        explanation: detail.clone(),
                        confidence: 0.0,
                        signals: serde_json::json!({ "equity": equity, "peak": rt.peak_equity }),
                        decided_by: "risk".into(),
                        used_llm: false,
                        model: None,
                        latency_ms: 0.0,
                        actions: vec![],
                        rejections: vec![detail.clone()],
                    });
                    on_progress(Progress::AgentHalted {
                        agent_id: rt.spec.agent_id,
                        agent_name: rt.spec.name.clone(),
                        reason: detail,
                    });
                    continue;
                }

                let ctx = AgentContext {
                    agent_id: rt.spec.agent_id,
                    agent_name: &rt.spec.name,
                    strategy: &rt.spec.strategy,
                    risk_limits: to_view(&rt.limits),
                    strategy_notes: &rt.notes,
                    allow_llm,
                    config: rt.spec.config.clone(),
                };
                let req = snapshot::build_request(
                    &engine,
                    &cfg.session_id,
                    tick,
                    Mode::Backtest,
                    &window,
                    &ctx,
                    &cfg.indicators,
                    bundle_limits,
                    leaderboard.clone(),
                );
                let response = client.decide(&req);
                apply_decision(&mut engine, rt, &response, tick, ts, on_progress);
            }
            tick += 1;
        }

        // --- record equity -------------------------------------------------
        let marks = engine.marks();
        for rt in runtimes.iter_mut() {
            if let Some(pf) = engine.portfolio(rt.spec.agent_id) {
                let equity = pf.equity(&marks).to_f64();
                rt.peak_equity = rt.peak_equity.max(equity);
                rt.curve.push((
                    ts,
                    equity,
                    pf.cash.to_f64(),
                    pf.gross_exposure(&marks).to_f64(),
                ));
            }
        }

        if step % 200 == 0 || step + 1 == timeline.len() {
            on_progress(Progress::Tick {
                tick,
                bars: bars_seen,
                ts,
                fraction: (step + 1) as f64 / timeline.len() as f64,
            });
        }
    }

    engine.force_close_all();

    // --- assemble results --------------------------------------------------
    let agents: Vec<AgentResult> = runtimes
        .iter()
        .map(|rt| build_agent_result(&engine, rt, cfg.starting_cash, periods_per_year))
        .collect();

    let baseline = run_baseline(cfg, &instruments, &dataset, &timeline, periods_per_year)?;

    let elapsed_ms = started.elapsed().as_secs_f64() * 1000.0;
    on_progress(Progress::Finished { elapsed_ms });

    Ok(BacktestResult {
        session_id: cfg.session_id.clone(),
        symbols,
        interval: cfg.interval.clone(),
        from_ts: timeline.first().copied().unwrap_or(0),
        to_ts: timeline.last().copied().unwrap_or(0),
        bars: timeline.len(),
        starting_cash: cfg.starting_cash,
        agents,
        baseline,
        fill_model,
        elapsed_ms,
    })
}

fn to_view(l: &RiskLimits) -> crate::contract::RiskLimitsView {
    crate::contract::RiskLimitsView {
        max_position_notional: l.max_position_notional,
        max_gross_exposure: l.max_gross_exposure,
        max_order_notional: l.max_order_notional,
        max_orders_per_tick: l.max_orders_per_tick,
        max_drawdown_frac: l.max_drawdown_frac,
        price_collar_frac: l.price_collar_frac,
        allow_short: l.allow_short,
        allowed_symbols: l.allowed_symbols.clone(),
    }
}

fn build_leaderboard(
    engine: &SimEngine,
    runtimes: &[AgentRuntime],
    starting_cash: f64,
) -> Vec<crate::contract::LeaderboardEntry> {
    let marks = engine.marks();
    let mut v: Vec<_> = runtimes
        .iter()
        .filter_map(|rt| {
            let pf = engine.portfolio(rt.spec.agent_id)?;
            let equity = pf.equity(&marks).to_f64();
            Some(crate::contract::LeaderboardEntry {
                agent_name: rt.spec.name.clone(),
                equity,
                return_frac: if starting_cash > 0.0 {
                    equity / starting_cash - 1.0
                } else {
                    0.0
                },
                sharpe: 0.0,
                max_drawdown: if rt.peak_equity > 0.0 {
                    (rt.peak_equity - equity) / rt.peak_equity
                } else {
                    0.0
                },
                num_trades: engine.round_trips_for(rt.spec.agent_id).len() as i64,
            })
        })
        .collect();
    v.sort_by(|a, b| b.equity.partial_cmp(&a.equity).unwrap_or(std::cmp::Ordering::Equal));
    v
}

/// Run one agent's actions through the risk gate and then the engine.
fn apply_decision(
    engine: &mut SimEngine,
    rt: &mut AgentRuntime,
    response: &DecisionResponse,
    tick: u64,
    ts: Ts,
    on_progress: &mut dyn FnMut(Progress),
) {
    let marks = engine.marks();
    let mut orders_this_tick = 0u32;
    let mut action_labels = Vec::new();
    let mut rejection_labels = Vec::new();

    for action in &response.actions {
        match action {
            Action::WriteNote { note, tag } => {
                action_labels.push(format!("note: {note}"));
                rt.notes.push(StrategyNote {
                    ts,
                    note: note.clone(),
                    tag: tag.clone(),
                });
                // Keep memory bounded: an agent that writes a note every tick
                // would otherwise send a megabyte of its own history back to
                // itself by the end of a long run.
                if rt.notes.len() > 50 {
                    rt.notes.remove(0);
                }
                continue;
            }
            Action::Hold => {
                action_labels.push("hold".into());
                continue;
            }
            Action::CancelOrder { order_id } => {
                action_labels.push(format!("cancel #{order_id}"));
                engine.cancel(rt.spec.agent_id, *order_id);
                continue;
            }
            Action::PlaceOrder {
                symbol,
                side,
                qty,
                order_type,
                limit_price,
                ..
            } => {
                action_labels.push(format!(
                    "{side} {qty} {symbol} ({order_type}{})",
                    limit_price
                        .map(|p| format!(" @ {p}"))
                        .unwrap_or_default()
                ));

                // Universe check first. A symbol an agent invented is more
                // usefully reported as "outside your universe" than as an
                // internal lookup failure, and the policy layer owns that call.
                if !rt.limits.allowed_symbols.is_empty()
                    && !rt.limits.allowed_symbols.contains(symbol)
                {
                    rejection_labels
                        .push(format!("{symbol} is not in this agent's universe"));
                    *rt.rejections.entry("symbol_not_allowed".into()).or_default() += 1;
                    continue;
                }
                let Some(id) = engine.lookup(symbol) else {
                    rejection_labels.push(format!("unknown symbol {symbol}"));
                    *rt.rejections.entry("unknown_symbol".into()).or_default() += 1;
                    continue;
                };
                let state = engine.market_state(id);
                let is_buy = side.eq_ignore_ascii_case("buy");
                let reference = if is_buy { state.ask } else { state.bid };
                let pf = engine.portfolio(rt.spec.agent_id);
                let equity = pf.map(|p| p.equity(&marks).to_f64()).unwrap_or(0.0);

                let proposed = ProposedOrder {
                    symbol: symbol.clone(),
                    side: side.clone(),
                    qty: *qty,
                    reference_price: reference.to_f64(),
                    mid_price: state.mid().to_f64(),
                    limit_price: if order_type.eq_ignore_ascii_case("limit") {
                        *limit_price
                    } else {
                        None
                    },
                    market_open: state.is_open,
                };
                let risk_state = RiskState {
                    equity,
                    peak_equity: rt.peak_equity,
                    gross_exposure: pf.map(|p| p.gross_exposure(&marks).to_f64()).unwrap_or(0.0),
                    position_qty: pf.map(|p| p.position(id).qty.to_f64()).unwrap_or(0.0),
                    orders_this_tick,
                    halted: rt.halted,
                };

                match risk::check(&rt.limits, &risk_state, &proposed) {
                    RiskVerdict::Allow => {
                        orders_this_tick += 1;
                        if let Some(outcome) = engine.apply_action(rt.spec.agent_id, action) {
                            if let Some(reason) = &outcome.rejected {
                                rejection_labels.push(describe_rejection(reason));
                                *rt.rejections
                                    .entry(rejection_kind(reason).to_string())
                                    .or_default() += 1;
                            }
                        }
                    }
                    RiskVerdict::Reject { code, detail } => {
                        rejection_labels.push(detail);
                        *rt.rejections.entry(code).or_default() += 1;
                    }
                    RiskVerdict::Halt { code, detail } => {
                        rejection_labels.push(detail.clone());
                        *rt.rejections.entry(code).or_default() += 1;
                        rt.halted = true;
                        engine.halt_agent(rt.spec.agent_id);
                        on_progress(Progress::AgentHalted {
                            agent_id: rt.spec.agent_id,
                            agent_name: rt.spec.name.clone(),
                            reason: detail,
                        });
                        break;
                    }
                }
            }
        }
    }

    if response.reasoning.used_llm {
        rt.llm_calls += 1;
    }
    if let Some(err) = &response.error {
        rejection_labels.push(format!("agent error: {err}"));
        *rt.rejections.entry("agent_error".into()).or_default() += 1;
    }

    rt.reasoning.push(ReasoningEvent {
        ts,
        tick,
        agent_id: rt.spec.agent_id,
        agent_name: rt.spec.name.clone(),
        thesis: response.reasoning.thesis.clone(),
        explanation: response.reasoning.explanation.clone(),
        confidence: response.reasoning.confidence,
        signals: response.reasoning.signals.clone(),
        decided_by: response.reasoning.decided_by.clone(),
        used_llm: response.reasoning.used_llm,
        model: response.reasoning.model.clone(),
        latency_ms: response.latency_ms,
        actions: action_labels,
        rejections: rejection_labels,
    });
}

fn build_agent_result(
    engine: &SimEngine,
    rt: &AgentRuntime,
    starting_cash: f64,
    periods_per_year: f64,
) -> AgentResult {
    let curve = equity_curve(&rt.curve);
    let metrics = metrics_for(engine, rt.spec.agent_id, &curve, periods_per_year);
    let fills = engine.fills_for(rt.spec.agent_id);
    let mut rejection_counts: Vec<(String, u32)> =
        rt.rejections.iter().map(|(k, v)| (k.clone(), *v)).collect();
    rejection_counts.sort_by(|a, b| b.1.cmp(&a.1));

    AgentResult {
        agent_id: rt.spec.agent_id,
        agent_name: rt.spec.name.clone(),
        strategy: rt.spec.strategy.clone(),
        starting_cash,
        final_equity: curve.last().map(|p| p.equity).unwrap_or(starting_cash),
        metrics,
        equity_curve: curve,
        fills: fills.iter().map(FillView::from).collect(),
        round_trips: engine
            .round_trips_for(rt.spec.agent_id)
            .iter()
            .map(RoundTripView::from)
            .collect(),
        reasoning: rt.reasoning.clone(),
        rejection_counts,
        agent_vs_agent_fills: fills.iter().filter(|f| f.vs_agent).count() as u32,
        llm_calls: rt.llm_calls,
    }
}

/// Buy-and-hold, equal weighted across the universe.
///
/// Run in its own engine instance with the same instruments, data and fill
/// model. Separate rather than shared on purpose: the baseline's own market
/// impact should not perturb the strategies it exists to measure.
fn run_baseline(
    cfg: &BacktestConfig,
    instruments: &[Instrument],
    dataset: &DataSet,
    timeline: &[Ts],
    periods_per_year: f64,
) -> Result<AgentResult> {
    // The baseline must face the identical model, including this.
    let mut fill_model = cfg.fill_model;
    fill_model.periods_per_year = periods_per_year;

    let mut engine = SimEngine::new(
        instruments.to_vec(),
        EngineConfig {
            mode: Mode::Backtest,
            fill_params: fill_model,
            enforce_cash: true,
            ..Default::default()
        },
    );
    engine.register_agent(BASELINE_AGENT, Notional::from_f64(cfg.starting_cash));

    let bar_index: HashMap<String, HashMap<Ts, data::Bar>> = dataset
        .series
        .iter()
        .map(|(sym, s)| {
            (
                sym.clone(),
                s.bars.iter().map(|b| (b.ts, *b)).collect::<HashMap<_, _>>(),
            )
        })
        .collect();

    let half_spread = cfg.fill_model.half_spread_bps / 10_000.0;
    // Hold back a slice of capital for costs: buying with 100% of cash fails the
    // engine's cash check once the spread and fee are added, and a baseline that
    // silently bought nothing would flatter every strategy.
    let per_symbol = (cfg.starting_cash / instruments.len() as f64) * 0.98;
    let mut bought: HashMap<u32, bool> = HashMap::new();
    let mut curve = Vec::new();

    for ts in timeline.iter().copied() {
        for inst in instruments {
            let Some(bar) = bar_index.get(&inst.symbol).and_then(|m| m.get(&ts)) else {
                continue;
            };
            let close = bar.close.to_f64();
            engine.update_market(
                inst.id,
                ts,
                Price::from_f64(close * (1.0 - half_spread)),
                Price::from_f64(close * (1.0 + half_spread)),
                bar.close,
                bar.volume,
                true,
            );
            if !bought.get(&inst.id).copied().unwrap_or(false) {
                let ask = engine.market_state(inst.id).ask;
                let qty = Notional::from_f64(per_symbol).units_at(ask);
                let out = engine.submit(
                    BASELINE_AGENT,
                    inst.id,
                    arena_core::Side::Buy,
                    arena_core::OrderKind::Market,
                    qty,
                    arena_core::TimeInForce::Ioc,
                );
                if !out.filled_qty().is_zero() {
                    bought.insert(inst.id, true);
                }
            }
        }
        engine.set_ts(ts);
        let marks = engine.marks();
        if let Some(pf) = engine.portfolio(BASELINE_AGENT) {
            curve.push((
                ts,
                pf.equity(&marks).to_f64(),
                pf.cash.to_f64(),
                pf.gross_exposure(&marks).to_f64(),
            ));
        }
    }
    engine.force_close_all();

    let curve = equity_curve(&curve);
    let metrics = metrics_for(&engine, BASELINE_AGENT, &curve, periods_per_year);
    Ok(AgentResult {
        agent_id: BASELINE_AGENT,
        agent_name: "buy-and-hold".into(),
        strategy: "baseline".into(),
        starting_cash: cfg.starting_cash,
        final_equity: curve.last().map(|p| p.equity).unwrap_or(cfg.starting_cash),
        metrics,
        equity_curve: curve,
        fills: engine
            .fills_for(BASELINE_AGENT)
            .iter()
            .map(FillView::from)
            .collect(),
        round_trips: engine
            .round_trips_for(BASELINE_AGENT)
            .iter()
            .map(RoundTripView::from)
            .collect(),
        reasoning: Vec::new(),
        rejection_counts: Vec::new(),
        agent_vs_agent_fills: 0,
        llm_calls: 0,
    })
}

/// Synthesize a deterministic price series. Used by tests and by `--demo` so the
/// engine can be exercised without any network access.
pub fn synthetic_series(
    symbol: &str,
    interval: Interval,
    bars: usize,
    start_price: f64,
    drift_per_bar: f64,
    amplitude: f64,
) -> Series {
    let step = interval.nanos();
    let out = (0..bars)
        .map(|i| {
            let t = i as f64;
            // A rising trend with a slow oscillation on top: enough structure
            // for a momentum agent and a contrarian agent to disagree.
            let close = start_price * (1.0 + drift_per_bar * t)
                + amplitude * (t / 9.0).sin()
                + amplitude * 0.4 * (t / 2.3).cos();
            let close = close.max(0.01);
            let spread = close * 0.004;
            data::Bar {
                ts: 1_600_000_000_000_000_000 + step * i as i64,
                open: Price::from_f64(close - spread * 0.5),
                high: Price::from_f64(close + spread),
                low: Price::from_f64(close - spread),
                close: Price::from_f64(close),
                volume: Qty::from_f64(5_000.0 + 1_000.0 * (t / 5.0).sin().abs()),
            }
        })
        .collect();
    Series {
        symbol: symbol.to_string(),
        interval,
        bars: out,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::agent::FnAgent;
    use crate::contract::{DecisionRequest, Reasoning};
    use std::io::Write;

    /// Tests run in parallel, so each needs its own file: a shared path means
    /// one test truncating another's data mid-read.
    fn write_series(series: &Series) -> PathBuf {
        use std::sync::atomic::{AtomicU32, Ordering};
        static SEQ: AtomicU32 = AtomicU32::new(0);
        let dir = std::env::temp_dir().join("arena-backtest-tests");
        std::fs::create_dir_all(&dir).unwrap();
        let p = dir.join(format!(
            "{}-{}.csv",
            series.symbol.replace('/', "_"),
            SEQ.fetch_add(1, Ordering::Relaxed)
        ));
        let mut f = std::fs::File::create(&p).unwrap();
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
        p
    }

    fn config(path: PathBuf, strategy: &str) -> BacktestConfig {
        BacktestConfig {
            session_id: "test".into(),
            symbols: vec![SymbolSpec {
                symbol: "BTC-USD".into(),
                path,
                class: "crypto".into(),
            }],
            interval: "1d".into(),
            starting_cash: 100_000.0,
            fill_model: FillModel::default(),
            agents: vec![AgentSpec {
                agent_id: 1,
                name: "test-agent".into(),
                strategy: strategy.into(),
                config: serde_json::json!({}),
                risk_limits: None,
                endpoint: None,
            }],
            warmup_bars: 5,
            llm_every_n: 0,
            ..Default::default()
        }
    }

    fn buy_once() -> FnAgent<impl Fn(&DecisionRequest) -> DecisionResponse + Send> {
        FnAgent(|req: &DecisionRequest| {
            let flat = req.portfolio.positions.is_empty();
            DecisionResponse {
                actions: if flat {
                    vec![Action::PlaceOrder {
                        symbol: "BTC-USD".into(),
                        side: "buy".into(),
                        qty: 0.1,
                        order_type: "market".into(),
                        limit_price: None,
                        tif: None,
                    }]
                } else {
                    vec![Action::Hold]
                },
                reasoning: Reasoning {
                    thesis: "buy and sit".into(),
                    ..Default::default()
                },
                ..Default::default()
            }
        })
    }

    #[test]
    fn a_full_backtest_produces_a_curve_metrics_and_a_baseline() {
        let series = synthetic_series("BTC-USD", Interval::Day, 200, 20_000.0, 0.002, 400.0);
        let path = write_series(&series);
        let cfg = config(path, "momentum");
        let mut events = Vec::new();
        let result = run(&cfg, &buy_once(), &mut |p| events.push(p)).unwrap();

        assert_eq!(result.bars, 200);
        assert_eq!(result.agents.len(), 1);
        let a = &result.agents[0];
        assert_eq!(a.equity_curve.len(), 200);
        assert!(a.equity_curve.iter().all(|p| p.equity.is_finite()));
        assert!(!a.fills.is_empty(), "the agent should have traded");
        assert!(a.metrics.num_periods > 0);

        assert!(!result.baseline.fills.is_empty(), "baseline must actually buy");
        assert!(result.baseline.metrics.total_return > 0.0, "the series rises");

        assert!(matches!(events.first(), Some(Progress::Started { .. })));
        assert!(matches!(events.last(), Some(Progress::Finished { .. })));
    }

    #[test]
    fn positions_reconcile_to_flat_by_the_end() {
        let series = synthetic_series("BTC-USD", Interval::Day, 120, 20_000.0, 0.001, 300.0);
        let cfg = config(write_series(&series), "momentum");
        let result = run(&cfg, &buy_once(), &mut |_| {}).unwrap();
        // force_close_all books the open position as a round trip, so every
        // position the agent took is accounted for in the trade statistics.
        let a = &result.agents[0];
        assert!(!a.round_trips.is_empty());
        assert!(a.round_trips.iter().any(|r| r.forced_close));
    }

    #[test]
    fn an_agent_that_never_trades_ends_exactly_where_it_started() {
        let series = synthetic_series("BTC-USD", Interval::Day, 100, 20_000.0, 0.003, 200.0);
        let cfg = config(write_series(&series), "hold");
        let result = run(&cfg, &crate::agent::HoldAgent, &mut |_| {}).unwrap();
        let a = &result.agents[0];
        assert_eq!(a.final_equity, 100_000.0);
        assert_eq!(a.metrics.total_return, 0.0);
        assert_eq!(a.metrics.max_drawdown, 0.0);
        assert!(a.fills.is_empty());
    }

    #[test]
    fn the_risk_gate_blocks_an_oversized_order_and_records_why() {
        let series = synthetic_series("BTC-USD", Interval::Day, 80, 20_000.0, 0.001, 100.0);
        let mut cfg = config(write_series(&series), "reckless");
        cfg.agents[0].risk_limits = Some(RiskLimits {
            max_order_notional: 1_000.0,
            ..RiskLimits::default()
        });
        // Ask for $2m of BTC every single bar.
        let greedy = FnAgent(|_: &DecisionRequest| DecisionResponse {
            actions: vec![Action::PlaceOrder {
                symbol: "BTC-USD".into(),
                side: "buy".into(),
                qty: 100.0,
                order_type: "market".into(),
                limit_price: None,
                tif: None,
            }],
            ..Default::default()
        });
        let result = run(&cfg, &greedy, &mut |_| {}).unwrap();
        let a = &result.agents[0];
        assert!(a.fills.is_empty(), "nothing should have got through");
        assert!(
            a.rejection_counts.iter().any(|(k, _)| k == "order_notional"),
            "rejections were {:?}",
            a.rejection_counts
        );
        assert_eq!(a.final_equity, 100_000.0);
    }

    #[test]
    fn a_hallucinated_symbol_is_rejected_not_crashed_on() {
        let series = synthetic_series("BTC-USD", Interval::Day, 60, 20_000.0, 0.001, 100.0);
        let cfg = config(write_series(&series), "confused");
        let confused = FnAgent(|_: &DecisionRequest| DecisionResponse {
            actions: vec![Action::PlaceOrder {
                symbol: "DOGECOIN-MOON".into(),
                side: "buy".into(),
                qty: 1.0,
                order_type: "market".into(),
                limit_price: None,
                tif: None,
            }],
            ..Default::default()
        });
        let result = run(&cfg, &confused, &mut |_| {}).unwrap();
        assert!(result.agents[0]
            .rejection_counts
            .iter()
            .any(|(k, _)| k == "symbol_not_allowed"));
    }

    #[test]
    fn a_blown_up_agent_is_halted_and_stops_trading() {
        let series = synthetic_series("BTC-USD", Interval::Day, 150, 20_000.0, -0.004, 100.0);
        let mut cfg = config(write_series(&series), "doomed");
        cfg.agents[0].risk_limits = Some(RiskLimits {
            max_drawdown_frac: 0.05,
            max_order_notional: 90_000.0,
            max_position_notional: 90_000.0,
            max_gross_exposure: 90_000.0,
            ..RiskLimits::default()
        });
        let all_in = FnAgent(|req: &DecisionRequest| {
            let flat = req.portfolio.positions.is_empty();
            DecisionResponse {
                actions: if flat {
                    vec![Action::PlaceOrder {
                        symbol: "BTC-USD".into(),
                        side: "buy".into(),
                        qty: 4.0,
                        order_type: "market".into(),
                        limit_price: None,
                        tif: None,
                    }]
                } else {
                    vec![Action::Hold]
                },
                ..Default::default()
            }
        });
        let mut halted = None;
        let result = run(&cfg, &all_in, &mut |p| {
            if let Progress::AgentHalted { reason, .. } = p {
                halted = Some(reason);
            }
        })
        .unwrap();
        assert!(halted.is_some(), "a 5% drawdown limit on a falling market must halt");
        assert!(result.agents[0]
            .rejection_counts
            .iter()
            .any(|(k, _)| k == "max_drawdown"));
    }

    #[test]
    fn slippage_makes_a_round_trip_at_the_same_price_a_loss() {
        // The clearest statement that fills are not free: buy and immediately
        // sell at an unchanged price and you must be down by the spread plus
        // two fees.
        let mut bars = Vec::new();
        for i in 0..60 {
            bars.push(data::Bar {
                ts: 1_600_000_000_000_000_000 + Interval::Day.nanos() * i,
                open: Price::from_f64(100.0),
                high: Price::from_f64(100.0),
                low: Price::from_f64(100.0),
                close: Price::from_f64(100.0),
                volume: Qty::from_f64(1_000_000.0),
            });
        }
        let series = Series {
            symbol: "BTC-USD".into(),
            interval: Interval::Day,
            bars,
        };
        let mut cfg = config(write_series(&series), "churn");
        cfg.warmup_bars = 2;
        let churn = FnAgent(|req: &DecisionRequest| {
            let flat = req.portfolio.positions.is_empty();
            DecisionResponse {
                actions: vec![Action::PlaceOrder {
                    symbol: "BTC-USD".into(),
                    side: if flat { "buy".into() } else { "sell".into() },
                    qty: 10.0,
                    order_type: "market".into(),
                    limit_price: None,
                    tif: None,
                }],
                ..Default::default()
            }
        });
        let result = run(&cfg, &churn, &mut |_| {}).unwrap();
        let a = &result.agents[0];
        assert!(
            a.final_equity < 100_000.0,
            "churning a flat market must lose money, ended at {}",
            a.final_equity
        );
        assert!(a.metrics.total_return < 0.0);
    }

    #[test]
    fn llm_budget_controls_how_often_the_agent_may_call_out() {
        let series = synthetic_series("BTC-USD", Interval::Day, 100, 20_000.0, 0.001, 100.0);
        let mut cfg = config(write_series(&series), "momentum");
        cfg.llm_every_n = 10;
        cfg.warmup_bars = 5;

        let calls = std::sync::atomic::AtomicUsize::new(0);
        let counting = FnAgent(|req: &DecisionRequest| {
            DecisionResponse {
                actions: vec![Action::Hold],
                reasoning: Reasoning {
                    used_llm: req.allow_llm,
                    ..Default::default()
                },
                ..Default::default()
            }
        });
        let result = run(&cfg, &counting, &mut |_| {}).unwrap();
        let _ = calls;
        let a = &result.agents[0];
        let decisions = a.reasoning.len();
        // Roughly one in ten decisions may use the LLM.
        assert!(a.llm_calls > 0, "some decisions should be allowed an LLM call");
        assert!(
            (a.llm_calls as f64) < decisions as f64 * 0.2,
            "{} llm calls out of {decisions} decisions is too many",
            a.llm_calls
        );
    }

    #[test]
    fn warmup_prevents_trading_before_indicators_are_ready() {
        let series = synthetic_series("BTC-USD", Interval::Day, 100, 20_000.0, 0.001, 100.0);
        let mut cfg = config(write_series(&series), "eager");
        cfg.warmup_bars = 50;
        let result = run(&cfg, &buy_once(), &mut |_| {}).unwrap();
        let a = &result.agents[0];
        assert_eq!(a.reasoning.len(), 100 - 50, "decisions start only after warmup");
        assert!(a.fills[0].ts >= a.equity_curve[50].ts);
    }

    #[test]
    fn an_empty_symbol_list_is_an_error_not_an_empty_result() {
        let cfg = BacktestConfig::default();
        assert!(run(&cfg, &crate::agent::HoldAgent, &mut |_| {}).is_err());
    }
}
