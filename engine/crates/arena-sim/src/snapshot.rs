//! Building the decision bundle an agent receives.
//!
//! The agent's tools read from this bundle rather than calling back into the
//! platform mid-decision. That is a deliberate choice: during a backtest there
//! is no service to call, so a callback-based tool layer would need a second
//! implementation for history — and two decision paths is precisely how a
//! backtest stops predicting live behaviour. In the live arena the Go layer
//! assembles the identical structure, so the agent code cannot tell the
//! difference either.

use crate::contract::*;
use crate::data::Bar;
use crate::engine::SimEngine;
use crate::indicators::{self, IndicatorConfig, Technicals};
use arena_core::{AgentId, InstrumentId, Notional, Price};
use std::collections::{HashMap, HashSet};

/// Rolling per-instrument bar history, capped so a long backtest does not grow
/// its memory without bound.
#[derive(Debug, Clone)]
pub struct MarketWindow {
    capacity: usize,
    bars: HashMap<InstrumentId, Vec<Bar>>,
}

impl MarketWindow {
    pub fn new(capacity: usize) -> Self {
        Self {
            capacity: capacity.max(2),
            bars: HashMap::new(),
        }
    }

    pub fn push(&mut self, id: InstrumentId, bar: Bar) {
        let v = self.bars.entry(id).or_default();
        v.push(bar);
        if v.len() > self.capacity {
            // Drain from the front in one shot rather than `remove(0)` per bar,
            // which would make a long replay quadratic.
            let excess = v.len() - self.capacity;
            v.drain(0..excess);
        }
    }

    pub fn bars(&self, id: InstrumentId) -> &[Bar] {
        self.bars.get(&id).map(|v| v.as_slice()).unwrap_or(&[])
    }

    pub fn closes(&self, id: InstrumentId) -> Vec<f64> {
        self.bars(id).iter().map(|b| b.close.to_f64()).collect()
    }

    pub fn technicals(&self, id: InstrumentId, cfg: &IndicatorConfig) -> Technicals {
        let bars = self.bars(id);
        let highs: Vec<f64> = bars.iter().map(|b| b.high.to_f64()).collect();
        let lows: Vec<f64> = bars.iter().map(|b| b.low.to_f64()).collect();
        let closes: Vec<f64> = bars.iter().map(|b| b.close.to_f64()).collect();
        indicators::compute(&highs, &lows, &closes, cfg)
    }
}

/// Everything that varies per agent but not per instrument.
pub struct AgentContext<'a> {
    pub agent_id: AgentId,
    pub agent_name: &'a str,
    pub strategy: &'a str,
    pub risk_limits: RiskLimitsView,
    pub strategy_notes: &'a [StrategyNote],
    pub allow_llm: bool,
    pub config: serde_json::Value,
}

/// How much of each collection to include. Bundles are sent once per agent per
/// tick, so trimming them is the difference between a snappy live arena and one
/// that spends its time serialising.
#[derive(Debug, Clone, Copy)]
pub struct BundleLimits {
    pub history_bars: usize,
    pub book_depth: usize,
    pub recent_trades: usize,
    pub public_trades: usize,
    /// Above this many instruments, deep data is sent only for what the agent
    /// holds or has orders on; everything else is represented by its screening
    /// row alone.
    ///
    /// A handful of hand-picked symbols should behave exactly as they always
    /// have — the agent gets everything, and code written last month keeps
    /// working. A universe cannot: five hundred symbols at three hundred bars
    /// each is thirteen megabytes a decision. The threshold is where one turns
    /// into the other.
    pub full_depth_max: usize,
}

impl Default for BundleLimits {
    fn default() -> Self {
        Self {
            history_bars: 200,
            book_depth: 10,
            recent_trades: 25,
            public_trades: 25,
            full_depth_max: 25,
        }
    }
}

/// Assemble the request one agent sees this tick.
#[allow(clippy::too_many_arguments)]
pub fn build_request(
    engine: &SimEngine,
    session_id: &str,
    tick: u64,
    mode: Mode,
    window: &MarketWindow,
    ctx: &AgentContext<'_>,
    indicator_cfg: &IndicatorConfig,
    limits: BundleLimits,
    leaderboard: Vec<LeaderboardEntry>,
) -> DecisionRequest {
    let marks = engine.marks();
    let mut instruments = Vec::new();
    let mut quotes = Vec::new();
    let mut history = Vec::new();
    let mut technicals = Vec::new();
    let mut books = Vec::new();
    let mut screen_input: Vec<(String, bool, Vec<f64>, Vec<f64>, Vec<f64>, Vec<f64>)> = Vec::new();

    // Which symbols get deep data.
    //
    // Below the threshold, everything does — a hand-picked basket behaves
    // exactly as it always has, and agent code written before universes existed
    // keeps working unchanged. Above it, only what the agent is actually
    // involved in: its positions and its resting orders. Everything else is
    // represented by a screening row, which is the whole reason a universe fits
    // in a decision at all.
    let universe_size = engine.instruments().len();
    let trim_depth = universe_size > limits.full_depth_max;
    let mut deep: HashSet<String> = HashSet::new();
    if trim_depth {
        if let Some(pf) = engine.portfolio(ctx.agent_id) {
            for (id, pos) in pf.positions.iter() {
                if pos.qty != arena_core::Qty::ZERO {
                    if let Some(inst) = engine.instrument(*id) {
                        deep.insert(inst.symbol.clone());
                    }
                }
            }
        }
        for (id, _) in engine.open_orders_for(ctx.agent_id) {
            if let Some(inst) = engine.instrument(id) {
                deep.insert(inst.symbol.clone());
            }
        }
    }

    for inst in engine.instruments() {
        let state = engine.market_state(inst.id);
        instruments.push(InstrumentView {
            symbol: inst.symbol.clone(),
            class: format!("{:?}", inst.class).to_lowercase(),
            settlement: format!("{:?}", inst.settlement).to_lowercase(),
            tick_size: inst.tick_size.to_f64(),
            lot_size: inst.lot_size.to_f64(),
            venue: inst.venue.clone(),
            is_open: state.is_open,
            shortable: inst.shortable,
            event_title: None,
            expiry: inst.expiry,
        });

        let (bid, ask) = (state.bid.to_f64(), state.ask.to_f64());
        let mid = state.mid().to_f64();
        quotes.push(Quote {
            symbol: inst.symbol.clone(),
            bid,
            ask,
            last: state.last.to_f64(),
            volume: state.volume.to_f64(),
            spread_frac: if mid > 0.0 { (ask - bid) / mid } else { 0.0 },
        });

        let bars = window.bars(inst.id);

        // The screening row is built for every symbol, always. It is what makes
        // the universe visible at all, and it is cheap enough that trimming it
        // would save nothing worth the loss.
        screen_input.push((
            inst.symbol.clone(),
            state.is_open,
            bars.iter().map(|b| b.close.to_f64()).collect(),
            bars.iter().map(|b| b.high.to_f64()).collect(),
            bars.iter().map(|b| b.low.to_f64()).collect(),
            bars.iter().map(|b| b.volume.to_f64()).collect(),
        ));

        // Technicals are always sent, whatever the universe size.
        //
        // They are a fixed handful of floats — a couple of hundred bytes — and
        // they are what agents actually branch on. Trimming them to save that
        // blinds every existing agent the moment a universe crosses the
        // threshold: measured on a 99-symbol run, momentum made zero trades
        // because it reads `technicals()` and held nothing to be sent any.
        //
        // History is the expensive part: three hundred bars is about
        // twenty-seven kilobytes per symbol, a hundred times the cost. That,
        // and book depth, are what get reserved for symbols the agent is
        // actually involved in.
        technicals.push((inst.symbol.clone(), window.technicals(inst.id, indicator_cfg)));

        if trim_depth && !deep.contains(&inst.symbol) {
            continue;
        }

        let take = bars.len().saturating_sub(limits.history_bars);
        history.push((
            inst.symbol.clone(),
            bars[take..]
                .iter()
                .map(|b| HistoryBar {
                    ts: b.ts,
                    open: b.open.to_f64(),
                    high: b.high.to_f64(),
                    low: b.low.to_f64(),
                    close: b.close.to_f64(),
                    volume: b.volume.to_f64(),
                })
                .collect(),
        ));

        if let Some(snap) = engine.book_snapshot(inst.id, limits.book_depth) {
            books.push(BookView {
                symbol: inst.symbol.clone(),
                bids: snap
                    .bids
                    .iter()
                    .map(|l| BookSide {
                        price: l.price.to_f64(),
                        qty: l.qty.to_f64(),
                    })
                    .collect(),
                asks: snap
                    .asks
                    .iter()
                    .map(|l| BookSide {
                        price: l.price.to_f64(),
                        qty: l.qty.to_f64(),
                    })
                    .collect(),
            });
        }
    }

    let portfolio = build_portfolio_view(engine, ctx.agent_id, &marks);

    let fills = engine.fills_for(ctx.agent_id);
    let from = fills.len().saturating_sub(limits.recent_trades);
    let recent_trades = fills[from..]
        .iter()
        .map(|f| TradeView {
            ts: f.ts,
            symbol: f.symbol.clone(),
            side: if f.side == arena_core::Side::Buy {
                "buy".into()
            } else {
                "sell".into()
            },
            qty: f.qty.to_f64(),
            price: f.price.to_f64(),
            fee: f.fee.to_f64(),
            realized_pnl: f.realized_pnl.to_f64(),
            vs_agent: f.vs_agent,
        })
        .collect();

    let open_orders = engine
        .open_orders_for(ctx.agent_id)
        .into_iter()
        .map(|(id, o)| OpenOrderView {
            order_id: o.id,
            symbol: engine.symbol_of(id),
            side: if o.side == arena_core::Side::Buy {
                "buy".into()
            } else {
                "sell".into()
            },
            qty: o.original.to_f64(),
            remaining: o.remaining.to_f64(),
            price: o.price.to_f64(),
            ts: o.ts,
        })
        .collect();

    // Other agents' trades, anonymised to agent id. Exposing the tape is what
    // makes `get_other_agents_public_trades` meaningful and lets agents react to
    // one another rather than only to price.
    let mut public_trades: Vec<PublicTradeView> = engine
        .tape
        .iter()
        .rev()
        .filter(|t| t.is_agent_vs_agent() && t.taker_agent != ctx.agent_id)
        .take(limits.public_trades)
        .map(|t| PublicTradeView {
            ts: t.ts,
            agent_name: format!("agent-{}", t.taker_agent),
            symbol: engine.symbol_of(t.instrument),
            side: if t.taker_side == arena_core::Side::Buy {
                "buy".into()
            } else {
                "sell".into()
            },
            qty: t.qty.to_f64(),
            price: t.price.to_f64(),
        })
        .collect();
    public_trades.reverse();

    // Correlation needs every symbol's returns at once, so the screen is built
    // after the loop rather than inside it.
    let screen_bars: Vec<crate::screen::SymbolBars<'_>> = screen_input
        .iter()
        .map(|(symbol, is_open, closes, highs, lows, volumes)| crate::screen::SymbolBars {
            symbol,
            is_open: *is_open,
            closes,
            highs,
            lows,
            volumes,
        })
        .collect();
    let screen = crate::screen::build(&screen_bars, &crate::screen::ScreenConfig::default());

    DecisionRequest {
        session_id: session_id.to_string(),
        agent_id: ctx.agent_id,
        agent_name: ctx.agent_name.to_string(),
        strategy: ctx.strategy.to_string(),
        mode,
        ts: engine.ts(),
        tick,
        instruments,
        quotes,
        history,
        technicals,
        books,
        screen,
        portfolio,
        open_orders,
        recent_trades,
        risk_limits: ctx.risk_limits.clone(),
        public_trades,
        leaderboard,
        strategy_notes: ctx.strategy_notes.to_vec(),
        allow_llm: ctx.allow_llm,
        config: ctx.config.clone(),
    }
}

pub fn build_portfolio_view(
    engine: &SimEngine,
    agent: AgentId,
    marks: &HashMap<InstrumentId, Price>,
) -> PortfolioView {
    let Some(pf) = engine.portfolio(agent) else {
        return PortfolioView {
            cash: 0.0,
            equity: 0.0,
            starting_cash: 0.0,
            realized_pnl: 0.0,
            unrealized_pnl: 0.0,
            gross_exposure: 0.0,
            net_exposure: 0.0,
            fees_paid: 0.0,
            positions: Vec::new(),
        };
    };

    let positions = pf
        .positions
        .values()
        .filter(|p| !p.is_flat())
        .map(|p| {
            let mark = marks.get(&p.instrument).copied().unwrap_or(p.avg_price);
            PositionView {
                symbol: engine.symbol_of(p.instrument),
                qty: p.qty.to_f64(),
                avg_price: p.avg_price.to_f64(),
                mark: mark.to_f64(),
                unrealized_pnl: p.unrealized_pnl(mark).to_f64(),
                realized_pnl: p.realized_pnl.to_f64(),
                notional: p.exposure(mark).to_f64(),
            }
        })
        .collect();

    PortfolioView {
        cash: pf.cash.to_f64(),
        equity: pf.equity(marks).to_f64(),
        starting_cash: pf.starting_cash.to_f64(),
        realized_pnl: pf.realized_pnl().to_f64(),
        unrealized_pnl: pf.unrealized_pnl(marks).to_f64(),
        gross_exposure: pf.gross_exposure(marks).to_f64(),
        net_exposure: pf.net_exposure(marks).to_f64(),
        fees_paid: pf.total_fees().to_f64(),
        positions,
    }
}

/// Default risk limits, expressed relative to starting capital.
pub fn default_risk_limits(starting_cash: Notional, symbols: Vec<String>) -> RiskLimitsView {
    let cash = starting_cash.to_f64();
    RiskLimitsView {
        max_position_notional: cash * 0.5,
        max_gross_exposure: cash * 1.0,
        max_order_notional: cash * 0.25,
        max_orders_per_tick: 5,
        max_drawdown_frac: 0.35,
        price_collar_frac: 0.10,
        allow_short: true,
        allowed_symbols: symbols,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::EngineConfig;
    use crate::fillmodel::FillModel;
    use arena_core::{Instrument, Qty};

    fn bar(ts: i64, close: f64) -> Bar {
        Bar {
            ts,
            open: Price::from_f64(close),
            high: Price::from_f64(close * 1.01),
            low: Price::from_f64(close * 0.99),
            close: Price::from_f64(close),
            volume: Qty::from_f64(1000.0),
        }
    }

    #[test]
    fn window_caps_memory_and_keeps_the_newest_bars() {
        let mut w = MarketWindow::new(5);
        for i in 0..100 {
            w.push(1, bar(i, 100.0 + i as f64));
        }
        let bars = w.bars(1);
        assert_eq!(bars.len(), 5);
        assert_eq!(bars[4].close, Price::from_f64(199.0), "newest bar retained");
        assert_eq!(bars[0].close, Price::from_f64(195.0), "oldest evicted");
    }

    fn engine_with_data() -> (SimEngine, MarketWindow) {
        let instruments = vec![
            Instrument::crypto(1, "BTC-USD", "COINBASE", 0.01, 0.00000001),
            Instrument::equity(2, "AAPL"),
        ];
        let mut e = SimEngine::new(
            instruments,
            EngineConfig {
                fill_params: FillModel::frictionless(),
                ..Default::default()
            },
        );
        e.register_agent(1, Notional::from_f64(100_000.0));
        e.update_market(1, 1_000, Price::from_f64(99.0), Price::from_f64(101.0), Price::from_f64(100.0), Qty::from_f64(5000.0), true);
        // AAPL is closed: this is exactly the state an equities agent must see.
        e.update_market(2, 1_000, Price::from_f64(150.0), Price::from_f64(150.1), Price::from_f64(150.0), Qty::from_f64(1000.0), false);

        let mut w = MarketWindow::new(300);
        for i in 0..60 {
            w.push(1, bar(i, 100.0 + i as f64 * 0.5));
            w.push(2, bar(i, 150.0));
        }
        (e, w)
    }

    fn ctx() -> AgentContext<'static> {
        AgentContext {
            agent_id: 1,
            agent_name: "momo",
            strategy: "momentum",
            risk_limits: default_risk_limits(
                Notional::from_f64(100_000.0),
                vec!["BTC-USD".into(), "AAPL".into()],
            ),
            strategy_notes: &[],
            allow_llm: false,
            config: serde_json::json!({}),
        }
    }

    /// Build an engine over `n` symbols, so bundle size can be measured
    /// against universe size.
    fn engine_with_universe(n: usize) -> (SimEngine, MarketWindow) {
        let instruments: Vec<Instrument> = (0..n)
            .map(|i| Instrument::equity(i as u32 + 1, &format!("SYM{i}")))
            .collect();
        let mut e = SimEngine::new(
            instruments,
            EngineConfig {
                fill_params: FillModel::frictionless(),
                ..Default::default()
            },
        );
        e.register_agent(1, Notional::from_f64(100_000.0));

        let mut w = MarketWindow::new(300);
        for i in 0..n {
            let id = i as u32 + 1;
            e.update_market(
                id,
                1_000,
                Price::from_f64(99.0),
                Price::from_f64(101.0),
                Price::from_f64(100.0),
                Qty::from_f64(5000.0),
                true,
            );
            for b in 0..300 {
                w.push(id, bar(b, 100.0 + (b as f64 * 0.1) + i as f64));
            }
        }
        (e, w)
    }

    fn bundle_bytes(n: usize) -> usize {
        let (e, w) = engine_with_universe(n);
        let req = build_request(
            &e,
            "sess",
            1,
            Mode::Backtest,
            &w,
            &ctx(),
            &IndicatorConfig::default(),
            BundleLimits::default(),
            vec![],
        );
        serde_json::to_string(&req).unwrap().len()
    }

    /// The property this whole design exists to create.
    ///
    /// A decision used to carry three hundred bars for every instrument, which
    /// put five hundred symbols at roughly thirteen megabytes a decision and
    /// three gigabytes over a backtest. Screening replaces that with one row
    /// per symbol, so the bundle grows with the *number* of symbols rather than
    /// with symbols times history.
    ///
    /// Without this test the regression would be invisible: everything would
    /// keep working, just slower and larger every time somebody widened a
    /// universe.
    #[test]
    fn the_bundle_stays_flat_as_the_universe_grows() {
        let small = bundle_bytes(25);
        let large = bundle_bytes(400);

        // Sixteen times the symbols. Deep history is sent for none of the large
        // universe (the agent holds nothing), so the growth is screening rows
        // alone — linear and cheap, not linear in symbols times bars.
        assert!(
            large < small * 4,
            "400 symbols serialised to {large} bytes against {small} for 25; \
             deep data is not being trimmed"
        );

        // The number that matters in absolute terms. Every symbol carries a
        // screening row, an instrument, a quote and its technicals — about
        // nine hundred bytes. What it does *not* carry is three hundred bars of
        // history, which alone is twenty-seven kilobytes.
        //
        // Technicals stay because trimming them blinds the agent: measured on a
        // 99-symbol run, momentum made zero trades without them. The saving is
        // in history, and history is where the cost was.
        let per_symbol = large / 400;
        assert!(per_symbol < 1_100, "{per_symbol} bytes per symbol in a large universe");

        let projected_500 = per_symbol * 500;
        assert!(
            projected_500 < 1_000_000,
            "500 symbols projects to {projected_500} bytes a decision"
        );
    }

    /// A hand-picked basket must behave exactly as it always has. Agent code
    /// written before universes existed calls `history()` on any symbol it
    /// likes, and below the threshold that keeps working untouched.
    #[test]
    fn a_small_universe_still_gets_everything() {
        let (e, w) = engine_with_universe(10);
        let req = build_request(
            &e,
            "sess",
            1,
            Mode::Backtest,
            &w,
            &ctx(),
            &IndicatorConfig::default(),
            BundleLimits::default(),
            vec![],
        );
        assert_eq!(req.history.len(), 10, "a small basket lost its history");
        assert_eq!(req.technicals.len(), 10);
        assert_eq!(req.screen.len(), 10, "the screen covers every symbol regardless");
    }

    /// Above the threshold the screen still covers everything, even though
    /// deep data covers nothing. An agent that could not see the universe would
    /// have nothing to choose from.
    #[test]
    fn a_large_universe_screens_everything_and_deepens_nothing() {
        let (e, w) = engine_with_universe(100);
        let req = build_request(
            &e,
            "sess",
            1,
            Mode::Backtest,
            &w,
            &ctx(),
            &IndicatorConfig::default(),
            BundleLimits::default(),
            vec![],
        );
        assert_eq!(req.screen.len(), 100, "the agent cannot see its universe");
        assert!(req.history.is_empty(), "sent history for symbols it does not hold");
        // Technicals are cheap and are what agents branch on. Trimming them
        // made a 99-symbol momentum run trade nothing at all.
        assert_eq!(req.technicals.len(), 100, "the agent was blinded above the threshold");
        assert_eq!(req.instruments.len(), 100, "instruments are always listed");
        assert_eq!(req.quotes.len(), 100, "quotes are always listed");
    }

    #[test]
    fn bundle_carries_quotes_history_technicals_and_book() {
        let (e, w) = engine_with_data();
        let req = build_request(
            &e,
            "sess",
            7,
            Mode::Backtest,
            &w,
            &ctx(),
            &IndicatorConfig::default(),
            BundleLimits::default(),
            vec![],
        );
        assert_eq!(req.tick, 7);
        assert_eq!(req.instruments.len(), 2);
        assert_eq!(req.quotes.len(), 2);

        let btc_hist = req.history.iter().find(|(s, _)| s == "BTC-USD").unwrap();
        assert_eq!(btc_hist.1.len(), 60);

        let btc_tech = req.technicals.iter().find(|(s, _)| s == "BTC-USD").unwrap();
        assert!(btc_tech.1.rsi.is_some(), "60 bars is enough for RSI(14)");
        assert!(btc_tech.1.momentum.unwrap() > 0.0, "the series rises");

        let btc_book = req.books.iter().find(|b| b.symbol == "BTC-USD").unwrap();
        assert!(!btc_book.bids.is_empty() && !btc_book.asks.is_empty());
    }

    #[test]
    fn a_closed_market_is_visible_in_the_bundle() {
        let (e, w) = engine_with_data();
        let req = build_request(&e, "s", 0, Mode::Live, &w, &ctx(), &IndicatorConfig::default(), BundleLimits::default(), vec![]);
        let aapl = req.instruments.iter().find(|i| i.symbol == "AAPL").unwrap();
        let btc = req.instruments.iter().find(|i| i.symbol == "BTC-USD").unwrap();
        assert!(!aapl.is_open);
        assert!(btc.is_open);
    }

    #[test]
    fn spread_is_precomputed_so_agents_cannot_ignore_it_by_accident() {
        let (e, w) = engine_with_data();
        let req = build_request(&e, "s", 0, Mode::Backtest, &w, &ctx(), &IndicatorConfig::default(), BundleLimits::default(), vec![]);
        let btc = req.quotes.iter().find(|q| q.symbol == "BTC-USD").unwrap();
        assert!((btc.spread_frac - 0.02).abs() < 1e-9, "got {}", btc.spread_frac);
    }

    #[test]
    fn history_is_trimmed_to_the_bundle_limit() {
        let (e, w) = engine_with_data();
        let limits = BundleLimits {
            history_bars: 10,
            ..Default::default()
        };
        let req = build_request(&e, "s", 0, Mode::Backtest, &w, &ctx(), &IndicatorConfig::default(), limits, vec![]);
        let h = req.history.iter().find(|(s, _)| s == "BTC-USD").unwrap();
        assert_eq!(h.1.len(), 10);
        assert_eq!(h.1.last().unwrap().close, 129.5, "the newest bars are kept");
    }

    #[test]
    fn portfolio_view_reflects_an_open_position() {
        let (mut e, w) = engine_with_data();
        e.submit(
            1,
            1,
            arena_core::Side::Buy,
            arena_core::OrderKind::Market,
            Qty::from_f64(2.0),
            arena_core::TimeInForce::Ioc,
        );
        let req = build_request(&e, "s", 0, Mode::Backtest, &w, &ctx(), &IndicatorConfig::default(), BundleLimits::default(), vec![]);
        assert_eq!(req.portfolio.positions.len(), 1);
        let p = &req.portfolio.positions[0];
        assert_eq!(p.symbol, "BTC-USD");
        assert_eq!(p.qty, 2.0);
        assert!(req.portfolio.cash < req.portfolio.starting_cash);
        assert_eq!(req.recent_trades.len(), 1);
    }

    #[test]
    fn flat_positions_are_omitted_rather_than_sent_as_zeros() {
        let (mut e, w) = engine_with_data();
        e.submit(1, 1, arena_core::Side::Buy, arena_core::OrderKind::Market, Qty::from_f64(1.0), arena_core::TimeInForce::Ioc);
        e.submit(1, 1, arena_core::Side::Sell, arena_core::OrderKind::Market, Qty::from_f64(1.0), arena_core::TimeInForce::Ioc);
        let req = build_request(&e, "s", 0, Mode::Backtest, &w, &ctx(), &IndicatorConfig::default(), BundleLimits::default(), vec![]);
        assert!(req.portfolio.positions.is_empty());
    }

    #[test]
    fn risk_limits_scale_with_starting_capital() {
        let l = default_risk_limits(Notional::from_f64(50_000.0), vec!["BTC-USD".into()]);
        assert_eq!(l.max_position_notional, 25_000.0);
        assert_eq!(l.max_order_notional, 12_500.0);
        assert_eq!(l.allowed_symbols, vec!["BTC-USD".to_string()]);
    }
}
