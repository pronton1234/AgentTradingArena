//! `arena-live` — the engine as a long-lived process.
//!
//! Speaks newline-delimited JSON on stdin and stdout: one command per line, one
//! response per line, correlated by id. The Go orchestrator owns the clock, the
//! agents and the risk policy; this process owns the book, the fills and the
//! accounting, and it is the *same* [`SimEngine`] the backtest runner drives.
//! That is the whole point — a strategy's live fills come from the code that
//! produced its backtest fills.
//!
//! Newline-delimited JSON over a pipe rather than gRPC: at a few commands per
//! second the encoding is not the bottleneck, and being able to pipe a session's
//! commands into the binary by hand is worth more than the wire efficiency.

use anyhow::{anyhow, Context, Result};
use arena_core::{Instrument, InstrumentId, Notional, OrderKind, Price, Qty, Side, TimeInForce};
use arena_sim::contract::Mode;
use arena_sim::data::Bar;
use arena_sim::engine::{EngineConfig, SimEngine};
use arena_sim::fillmodel::FillModel;
use arena_sim::indicators::IndicatorConfig;
use arena_sim::snapshot::MarketWindow;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::io::{BufRead, Write};

#[derive(Debug, Deserialize)]
#[serde(tag = "cmd", rename_all = "snake_case")]
enum Command {
    /// Create the engine with a universe of instruments.
    Init {
        instruments: Vec<InstrumentSpec>,
        #[serde(default)]
        fill_model: Option<FillModel>,
        /// The live arena leaves cash enforcement to the Go risk layer, which
        /// can express it more precisely (margin, per-instrument caps) than the
        /// engine can.
        #[serde(default)]
        enforce_cash: bool,
    },
    RegisterAgent {
        agent_id: u32,
        starting_cash: f64,
    },
    /// Publish a quote and reseed synthetic liquidity around it.
    Market {
        symbol: String,
        ts: i64,
        bid: f64,
        ask: f64,
        last: f64,
        #[serde(default)]
        volume: f64,
        #[serde(default = "yes")]
        is_open: bool,
    },
    Submit {
        agent_id: u32,
        symbol: String,
        side: String,
        qty: f64,
        #[serde(default = "market_type")]
        order_type: String,
        #[serde(default)]
        limit_price: Option<f64>,
        #[serde(default)]
        tif: Option<String>,
    },
    Cancel {
        agent_id: u32,
        order_id: u64,
    },
    /// Cancel every resting order for an agent. Used when the risk layer halts
    /// one: leaving its quotes in the book would let a halted agent keep
    /// accumulating fills.
    Halt {
        agent_id: u32,
    },
    /// Append a completed bar to the rolling history.
    ///
    /// The orchestrator aggregates ticks into bars over its own interval and
    /// pushes them here, so every indicator is computed by the same code the
    /// backtest uses. Duplicating the indicator math in Go would mean a
    /// momentum agent could see one number live and a different one in a
    /// backtest of the identical period.
    Bar {
        symbol: String,
        ts: i64,
        open: f64,
        high: f64,
        low: f64,
        close: f64,
        #[serde(default)]
        volume: f64,
    },
    /// Resolve a binary market and pay out every holder.
    Settle {
        symbol: String,
        resolved_yes: bool,
    },
    /// Everything the orchestrator needs to build decision bundles and to push
    /// to the browser.
    Snapshot {
        #[serde(default = "default_depth")]
        depth: usize,
        /// Trades after this index on the tape. The orchestrator tracks its own
        /// cursor so the tape is streamed rather than resent every tick.
        #[serde(default)]
        since_trade: usize,
    },
    Ping,
}

fn yes() -> bool {
    true
}
fn market_type() -> String {
    "market".into()
}
fn default_depth() -> usize {
    10
}

#[derive(Debug, Deserialize)]
struct InstrumentSpec {
    symbol: String,
    #[serde(default = "crypto_class")]
    class: String,
    #[serde(default)]
    venue: String,
    #[serde(default = "default_tick")]
    tick_size: f64,
    #[serde(default)]
    lot_size: f64,
    #[serde(default)]
    expiry: Option<i64>,
    #[serde(default)]
    event_title: Option<String>,
}

fn crypto_class() -> String {
    "crypto".into()
}
fn default_tick() -> f64 {
    0.01
}

impl InstrumentSpec {
    fn into_instrument(self, id: InstrumentId) -> Instrument {
        let mut inst = match self.class.as_str() {
            "equity" | "stock" => Instrument::equity(id, &self.symbol),
            "event" | "prediction" => {
                Instrument::event(id, &self.symbol, self.expiry.unwrap_or(0))
            }
            _ => Instrument::crypto(
                id,
                &self.symbol,
                if self.venue.is_empty() { "COINBASE" } else { &self.venue },
                self.tick_size,
                if self.lot_size > 0.0 { self.lot_size } else { 0.00000001 },
            ),
        };
        if !self.venue.is_empty() {
            inst.venue = self.venue;
        }
        if self.tick_size > 0.0 {
            inst.tick_size = Price::from_f64(self.tick_size);
        }
        if self.lot_size > 0.0 {
            inst.lot_size = Qty::from_f64(self.lot_size);
        }
        inst
    }
}

#[derive(Debug, Serialize)]
struct Response {
    id: u64,
    ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    data: Option<serde_json::Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<String>,
}

#[derive(Debug, Deserialize)]
struct Envelope {
    #[serde(default)]
    id: u64,
    #[serde(flatten)]
    command: Command,
}

/// Run the command loop until stdin closes.
/// Engine plus the rolling bar history the indicators are computed from.
struct State {
    engine: SimEngine,
    window: MarketWindow,
    indicators: IndicatorConfig,
}

pub fn run() -> Result<()> {
    let stdin = std::io::stdin();
    let mut stdout = std::io::stdout();
    let mut engine: Option<State> = None;

    for line in stdin.lock().lines() {
        let line = line.context("reading stdin")?;
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }

        let (id, result) = match serde_json::from_str::<Envelope>(trimmed) {
            Ok(env) => {
                let id = env.id;
                (id, dispatch(&mut engine, env.command))
            }
            Err(e) => (0, Err(anyhow!("unparseable command: {e}"))),
        };

        let response = match result {
            Ok(data) => Response {
                id,
                ok: true,
                data: Some(data),
                error: None,
            },
            // A bad command is answered and the loop continues. The alternative
            // — exiting — would take down a live session over one malformed
            // line, which is a wildly disproportionate response.
            Err(e) => Response {
                id,
                ok: false,
                data: None,
                error: Some(format!("{e:#}")),
            },
        };

        serde_json::to_writer(&mut stdout, &response)?;
        stdout.write_all(b"\n")?;
        stdout.flush()?;
    }
    Ok(())
}

fn dispatch(engine: &mut Option<State>, cmd: Command) -> Result<serde_json::Value> {
    match cmd {
        Command::Init {
            instruments,
            fill_model,
            enforce_cash,
        } => {
            let built: Vec<Instrument> = instruments
                .into_iter()
                .enumerate()
                .map(|(i, spec)| spec.into_instrument(i as u32 + 1))
                .collect();
            let symbols: Vec<String> = built.iter().map(|i| i.symbol.clone()).collect();
            *engine = Some(State {
                engine: SimEngine::new(
                    built,
                    EngineConfig {
                        mode: Mode::Live,
                        fill_params: fill_model.unwrap_or_default(),
                        enforce_cash,
                        ..Default::default()
                    },
                ),
                // Enough history for the slowest indicator several times over.
                window: MarketWindow::new(400),
                indicators: IndicatorConfig::default(),
            });
            Ok(serde_json::json!({ "instruments": symbols }))
        }

        Command::Ping => Ok(serde_json::json!({ "pong": true })),

        other => {
            let state = engine
                .as_mut()
                .ok_or_else(|| anyhow!("engine not initialised; send an init command first"))?;
            dispatch_engine(state, other)
        }
    }
}

fn dispatch_engine(state: &mut State, cmd: Command) -> Result<serde_json::Value> {
    let engine = &mut state.engine;
    match cmd {
        Command::RegisterAgent {
            agent_id,
            starting_cash,
        } => {
            engine.register_agent(agent_id, Notional::from_f64(starting_cash));
            Ok(serde_json::json!({ "agent_id": agent_id }))
        }

        Command::Market {
            symbol,
            ts,
            bid,
            ask,
            last,
            volume,
            is_open,
        } => {
            let id = engine
                .lookup(&symbol)
                .ok_or_else(|| anyhow!("unknown symbol {symbol}"))?;
            engine.update_market(
                id,
                ts,
                Price::from_f64(bid),
                Price::from_f64(ask),
                Price::from_f64(last),
                Qty::from_f64(volume),
                is_open,
            );
            Ok(serde_json::json!({ "symbol": symbol, "ts": ts }))
        }

        Command::Submit {
            agent_id,
            symbol,
            side,
            qty,
            order_type,
            limit_price,
            tif,
        } => {
            let id = engine
                .lookup(&symbol)
                .ok_or_else(|| anyhow!("unknown symbol {symbol}"))?;
            let side = if side.eq_ignore_ascii_case("sell") {
                Side::Sell
            } else {
                Side::Buy
            };
            let kind = if order_type.eq_ignore_ascii_case("limit") {
                OrderKind::Limit {
                    price: Price::from_f64(
                        limit_price.ok_or_else(|| anyhow!("a limit order needs a limit_price"))?,
                    ),
                }
            } else {
                OrderKind::Market
            };
            let tif = match tif.as_deref() {
                Some("gtc") => TimeInForce::Gtc,
                Some("fok") => TimeInForce::Fok,
                Some("ioc") => TimeInForce::Ioc,
                _ if matches!(kind, OrderKind::Market) => TimeInForce::Ioc,
                _ => TimeInForce::Gtc,
            };

            let out = engine.submit(agent_id, id, side, kind, Qty::from_f64(qty), tif);
            Ok(serde_json::json!({
                "order_id": out.order_id,
                "resting": out.resting.to_f64(),
                "rejected": out.rejected,
                "fills": out.fills.iter().map(|f| serde_json::json!({
                    "ts": f.ts,
                    "symbol": f.symbol,
                    "side": if f.side == Side::Buy { "buy" } else { "sell" },
                    "qty": f.qty.to_f64(),
                    "price": f.price.to_f64(),
                    "fee": f.fee.to_f64(),
                    "realized_pnl": f.realized_pnl.to_f64(),
                    "vs_agent": f.vs_agent,
                })).collect::<Vec<_>>(),
            }))
        }

        Command::Cancel { agent_id, order_id } => Ok(serde_json::json!({
            "cancelled": engine.cancel(agent_id, order_id)
        })),

        Command::Halt { agent_id } => Ok(serde_json::json!({
            "cancelled_orders": engine.halt_agent(agent_id)
        })),

        Command::Settle {
            symbol,
            resolved_yes,
        } => {
            let id = engine
                .lookup(&symbol)
                .ok_or_else(|| anyhow!("unknown symbol {symbol}"))?;
            engine.settle_binary(id, resolved_yes);
            Ok(serde_json::json!({ "symbol": symbol, "resolved_yes": resolved_yes }))
        }

        Command::Bar {
            symbol,
            ts,
            open,
            high,
            low,
            close,
            volume,
        } => {
            let id = engine
                .lookup(&symbol)
                .ok_or_else(|| anyhow!("unknown symbol {symbol}"))?;
            state.window.push(
                id,
                Bar {
                    ts,
                    open: Price::from_f64(open),
                    high: Price::from_f64(high),
                    low: Price::from_f64(low),
                    close: Price::from_f64(close),
                    volume: Qty::from_f64(volume),
                },
            );
            Ok(serde_json::json!({
                "symbol": symbol,
                "bars": state.window.bars(id).len(),
            }))
        }

        Command::Snapshot { depth, since_trade } => Ok(snapshot(
            &state.engine,
            &state.window,
            &state.indicators,
            depth,
            since_trade,
        )),

        Command::Init { .. } | Command::Ping => unreachable!("handled by the caller"),
    }
}

fn snapshot(
    engine: &SimEngine,
    window: &MarketWindow,
    indicators: &IndicatorConfig,
    depth: usize,
    since_trade: usize,
) -> serde_json::Value {
    let marks = engine.marks();

    let instruments: Vec<serde_json::Value> = engine
        .instruments()
        .iter()
        .map(|inst| {
            let state = engine.market_state(inst.id);
            let book = engine.book_snapshot(inst.id, depth);
            let mid = state.mid().to_f64();
            let spread_frac = if mid > 0.0 {
                (state.ask.to_f64() - state.bid.to_f64()) / mid
            } else {
                0.0
            };
            serde_json::json!({
                "symbol": inst.symbol,
                "class": format!("{:?}", inst.class).to_lowercase(),
                "settlement": format!("{:?}", inst.settlement).to_lowercase(),
                "tick_size": inst.tick_size.to_f64(),
                "lot_size": inst.lot_size.to_f64(),
                "venue": inst.venue,
                "is_open": state.is_open,
                "shortable": inst.shortable,
                "expiry": inst.expiry,
                "bid": state.bid.to_f64(),
                "ask": state.ask.to_f64(),
                "last": state.last.to_f64(),
                "mid": mid,
                "volume": state.volume.to_f64(),
                "spread_frac": spread_frac,
                "book": book.map(|b| serde_json::json!({
                    "bids": b.bids.iter().map(|l| [l.price.to_f64(), l.qty.to_f64()]).collect::<Vec<_>>(),
                    "asks": b.asks.iter().map(|l| [l.price.to_f64(), l.qty.to_f64()]).collect::<Vec<_>>(),
                })),
                "technicals": window.technicals(inst.id, indicators),
                "history": window.bars(inst.id).iter().rev().take(240).rev().map(|b| serde_json::json!({
                    "ts": b.ts,
                    "open": b.open.to_f64(),
                    "high": b.high.to_f64(),
                    "low": b.low.to_f64(),
                    "close": b.close.to_f64(),
                    "volume": b.volume.to_f64(),
                })).collect::<Vec<_>>(),
            })
        })
        .collect();

    let agents: Vec<serde_json::Value> = engine
        .agents()
        .iter()
        .filter_map(|&agent| {
            let pf = engine.portfolio(agent)?;
            let positions: Vec<serde_json::Value> = pf
                .positions
                .values()
                .filter(|p| !p.is_flat())
                .map(|p| {
                    let mark = marks.get(&p.instrument).copied().unwrap_or(p.avg_price);
                    serde_json::json!({
                        "symbol": engine.symbol_of(p.instrument),
                        "qty": p.qty.to_f64(),
                        "avg_price": p.avg_price.to_f64(),
                        "mark": mark.to_f64(),
                        "unrealized_pnl": p.unrealized_pnl(mark).to_f64(),
                        "realized_pnl": p.realized_pnl.to_f64(),
                        "notional": p.exposure(mark).to_f64(),
                    })
                })
                .collect();

            let open_orders: Vec<serde_json::Value> = engine
                .open_orders_for(agent)
                .into_iter()
                .map(|(id, o)| {
                    serde_json::json!({
                        "order_id": o.id,
                        "symbol": engine.symbol_of(id),
                        "side": if o.side == Side::Buy { "buy" } else { "sell" },
                        "qty": o.original.to_f64(),
                        "remaining": o.remaining.to_f64(),
                        "price": o.price.to_f64(),
                        "ts": o.ts,
                    })
                })
                .collect();

            let fills = engine.fills_for(agent);
            let recent: Vec<serde_json::Value> = fills
                .iter()
                .rev()
                .take(25)
                .map(|f| {
                    serde_json::json!({
                        "ts": f.ts,
                        "symbol": f.symbol,
                        "side": if f.side == Side::Buy { "buy" } else { "sell" },
                        "qty": f.qty.to_f64(),
                        "price": f.price.to_f64(),
                        "fee": f.fee.to_f64(),
                        "realized_pnl": f.realized_pnl.to_f64(),
                        "vs_agent": f.vs_agent,
                    })
                })
                .collect();

            Some(serde_json::json!({
                "agent_id": agent,
                "cash": pf.cash.to_f64(),
                "equity": pf.equity(&marks).to_f64(),
                "starting_cash": pf.starting_cash.to_f64(),
                "realized_pnl": pf.realized_pnl().to_f64(),
                "unrealized_pnl": pf.unrealized_pnl(&marks).to_f64(),
                "gross_exposure": pf.gross_exposure(&marks).to_f64(),
                "net_exposure": pf.net_exposure(&marks).to_f64(),
                "fees_paid": pf.total_fees().to_f64(),
                "positions": positions,
                "open_orders": open_orders,
                "recent_trades": recent.into_iter().rev().collect::<Vec<_>>(),
                "round_trips": engine.round_trips_for(agent).len(),
                "agent_vs_agent_fills": fills.iter().filter(|f| f.vs_agent).count(),
            }))
        })
        .collect();

    // The tape is streamed from a cursor rather than resent whole: over a long
    // session it grows without bound, and the orchestrator only ever needs what
    // it has not seen.
    let tape: Vec<serde_json::Value> = engine
        .tape
        .iter()
        .skip(since_trade)
        .map(|t| {
            serde_json::json!({
                "ts": t.ts,
                "symbol": engine.symbol_of(t.instrument),
                "price": t.price.to_f64(),
                "qty": t.qty.to_f64(),
                "side": if t.taker_side == Side::Buy { "buy" } else { "sell" },
                "taker_agent": t.taker_agent,
                "maker_agent": t.maker_agent,
                "vs_agent": t.is_agent_vs_agent(),
            })
        })
        .collect();

    serde_json::json!({
        "ts": engine.ts(),
        "instruments": instruments,
        "agents": agents,
        "trades": tape,
        "tape_len": engine.tape.len(),
        "marks": marks.iter().map(|(id, p)| (engine.symbol_of(*id), p.to_f64()))
            .collect::<HashMap<String, f64>>(),
    })
}
