//! `arena-engine` — the backtest runner.
//!
//! Invoked as a subprocess by the Go platform, one process per job. Progress is
//! streamed as newline-delimited JSON on stdout and the final result is a single
//! JSON object on the last line. A subprocess per job is deliberate: jobs are
//! isolated from each other, a crash takes down one backtest rather than the
//! service, and parallelism is the operating system's problem rather than ours.
//!
//! Logs go to stderr so stdout stays a clean machine-readable stream.

mod live;

use anyhow::{Context, Result};
use arena_sim::agent::{AgentClient, HttpAgent};
use arena_sim::backtest::{self, BacktestConfig, Progress, SymbolSpec};
use arena_sim::builtin::BuiltinAgent;
use arena_sim::data::Interval;
use clap::{Parser, Subcommand};
use std::io::Write;
use std::path::PathBuf;
use std::time::Duration;

#[derive(Parser)]
#[command(name = "arena-engine", version, about = "Agent Trading Arena backtest engine")]
struct Cli {
    #[command(subcommand)]
    command: Command,
}

#[derive(Subcommand)]
enum Command {
    /// Run a backtest from a JSON job description.
    Backtest {
        /// Path to the job JSON, or `-` to read it from stdin.
        #[arg(long)]
        config: String,
        /// Write the result here instead of stdout.
        #[arg(long)]
        out: Option<PathBuf>,
        /// Use the deterministic built-in strategies instead of the agent
        /// service. Useful for smoke tests and for isolating engine problems
        /// from agent problems.
        #[arg(long)]
        builtin: bool,
    },
    /// Run a self-contained backtest on synthetic data with the built-in
    /// strategies. Requires no data files, no network and no agent service.
    Demo {
        #[arg(long, default_value_t = 400)]
        bars: usize,
        #[arg(long, default_value = "1d")]
        interval: String,
        /// Print the full result JSON rather than a human summary.
        #[arg(long)]
        json: bool,
    },
    /// Fight one duel from a JSON job description.
    Duel {
        /// Path to the duel JSON, or `-` to read it from stdin.
        #[arg(long)]
        config: String,
        /// Write the result here instead of stdout.
        #[arg(long)]
        out: Option<PathBuf>,
        /// Use the deterministic built-in strategies instead of the agent
        /// service, for smoke tests.
        #[arg(long)]
        builtin: bool,
    },
    /// Run as a long-lived engine process, taking newline-delimited JSON
    /// commands on stdin. This is what the live arena drives.
    Live,
    /// Print the JSON schema of a backtest job, for the platform layer.
    Spec,
}

fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_writer(std::io::stderr)
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| "info".into()),
        )
        .init();

    match Cli::parse().command {
        Command::Backtest {
            config,
            out,
            builtin,
        } => run_backtest(&config, out, builtin),
        Command::Duel {
            config,
            out,
            builtin,
        } => run_duel(&config, out, builtin),
        Command::Demo {
            bars,
            interval,
            json,
        } => run_demo(bars, &interval, json),
        Command::Live => live::run(),
        Command::Spec => {
            println!("{}", serde_json::to_string_pretty(&BacktestConfig::default())?);
            Ok(())
        }
    }
}

/// Emit one NDJSON progress line, flushing so the parent sees it immediately
/// rather than whenever the pipe buffer happens to fill.
fn emit(value: &serde_json::Value) {
    let mut stdout = std::io::stdout().lock();
    let _ = writeln!(stdout, "{value}");
    let _ = stdout.flush();
}

/// Fight one duel.
///
/// Each side is routed to whichever service serves it: a built-in strategy to
/// the Python agent service, somebody's authored code to the sandbox. The
/// endpoint is a property of the agent rather than of the job, because mixing
/// the two is the normal case rather than the exception.
fn run_duel(config_path: &str, out: Option<PathBuf>, builtin: bool) -> Result<()> {
    let raw = if config_path == "-" {
        std::io::read_to_string(std::io::stdin()).context("reading duel from stdin")?
    } else {
        std::fs::read_to_string(config_path)
            .with_context(|| format!("reading duel file {config_path}"))?
    };
    let cfg: arena_sim::duel::DuelConfig =
        serde_json::from_str(&raw).context("parsing duel JSON")?;

    let timeout = Duration::from_millis(cfg.agent_timeout_ms);
    let client: Box<dyn AgentClient> = if builtin {
        // Each side gets its own strategy, or the duel would be a strategy
        // playing itself.
        Box::new(
            arena_sim::agent::RoutingAgent::new(Box::new(BuiltinAgent::new(&cfg.opponent.strategy)))
                .route(
                    cfg.challenger.agent_id,
                    Box::new(BuiltinAgent::new(&cfg.challenger.strategy)),
                ),
        )
    } else {
        let default = HttpAgent::new(&cfg.agent_url, timeout);
        default
            .health(&cfg.agent_url)
            .context("agent service health check failed; start it or pass --builtin")?;
        let mut router = arena_sim::agent::RoutingAgent::new(Box::new(default));
        for spec in [&cfg.challenger, &cfg.opponent] {
            if let Some(endpoint) = &spec.endpoint {
                router = router.route(spec.agent_id, Box::new(HttpAgent::new(endpoint, timeout)));
            }
        }
        Box::new(router)
    };

    let result = arena_sim::duel::run(&cfg, client.as_ref(), &mut |p: Progress| {
        emit(&serde_json::json!({ "type": "progress", "data": p }));
    })?;

    match out {
        Some(path) => {
            std::fs::write(&path, serde_json::to_string(&result)?)
                .with_context(|| format!("writing result to {}", path.display()))?;
            emit(&serde_json::json!({ "type": "written", "path": path }));
        }
        None => emit(&serde_json::json!({ "type": "result", "data": result })),
    }
    Ok(())
}

fn run_backtest(config_path: &str, out: Option<PathBuf>, builtin: bool) -> Result<()> {
    let raw = if config_path == "-" {
        std::io::read_to_string(std::io::stdin()).context("reading job from stdin")?
    } else {
        std::fs::read_to_string(config_path)
            .with_context(|| format!("reading job file {config_path}"))?
    };
    let cfg: BacktestConfig = serde_json::from_str(&raw).context("parsing job JSON")?;

    let client: Box<dyn AgentClient> = if builtin {
        let strategy = cfg
            .agents
            .first()
            .map(|a| a.strategy.clone())
            .unwrap_or_else(|| "momentum".into());
        Box::new(BuiltinAgent::new(&strategy))
    } else {
        let timeout = Duration::from_millis(cfg.agent_timeout_ms);
        let default = HttpAgent::new(&cfg.agent_url, timeout);
        default
            .health(&cfg.agent_url)
            .context("agent service health check failed; start it or pass --builtin")?;

        // Route each agent to whatever serves it. A backtest routinely mixes a
        // built-in strategy from the agent service with somebody's sandboxed
        // Python, and without this the endpoint on an agent's spec was read
        // from the JSON and then silently ignored — every agent went to the
        // default service, which quietly ran a built-in strategy in place of
        // the user's code and returned a plausible result for the wrong agent.
        let mut router = arena_sim::agent::RoutingAgent::new(Box::new(default));
        for spec in &cfg.agents {
            if let Some(endpoint) = &spec.endpoint {
                router = router.route(spec.agent_id, Box::new(HttpAgent::new(endpoint, timeout)));
            }
        }
        Box::new(router)
    };

    // With more than one agent and a single built-in strategy the comparison
    // would be meaningless, so route each agent to its own built-in.
    let result = if builtin && cfg.agents.len() > 1 {
        run_multi_builtin(&cfg)?
    } else {
        backtest::run(&cfg, client.as_ref(), &mut |p: Progress| {
            emit(&serde_json::json!({ "type": "progress", "data": p }));
        })?
    };

    let payload = serde_json::json!({ "type": "result", "data": result });
    match out {
        Some(path) => {
            std::fs::write(&path, serde_json::to_string(&result)?)
                .with_context(|| format!("writing result to {}", path.display()))?;
            emit(&serde_json::json!({ "type": "written", "path": path }));
        }
        None => emit(&payload),
    }
    Ok(())
}

/// Run each agent against its own built-in strategy and merge the results.
///
/// Each agent gets its own run because a built-in client is a single strategy;
/// the *baseline* is identical across runs, so merging is sound.
fn run_multi_builtin(cfg: &BacktestConfig) -> Result<arena_sim::report::BacktestResult> {
    let mut merged: Option<arena_sim::report::BacktestResult> = None;
    for spec in &cfg.agents {
        let single = BacktestConfig {
            agents: vec![spec.clone()],
            ..cfg.clone()
        };
        let client = BuiltinAgent::new(&spec.strategy);
        let r = backtest::run(&single, &client, &mut |p: Progress| {
            emit(&serde_json::json!({ "type": "progress", "data": p }));
        })?;
        match merged.as_mut() {
            None => merged = Some(r),
            Some(m) => m.agents.extend(r.agents),
        }
    }
    merged.ok_or_else(|| anyhow::anyhow!("no agents configured"))
}

fn run_demo(bars: usize, interval: &str, as_json: bool) -> Result<()> {
    let interval = Interval::parse(interval)?;
    let dir = std::env::temp_dir().join("arena-demo");
    std::fs::create_dir_all(&dir)?;

    // Two instruments with different characters: a trending one and a
    // choppy, mean-reverting one, so momentum and contrarian do not both win.
    let specs = [
        ("BTC-USD", 20_000.0, 0.0018, 350.0),
        ("ETH-USD", 1_500.0, 0.0004, 90.0),
    ];
    let mut symbols = Vec::new();
    for (symbol, start, drift, amp) in specs {
        let series = backtest::synthetic_series(symbol, interval, bars, start, drift, amp);
        let path = dir.join(format!("{symbol}.csv"));
        let mut f = std::fs::File::create(&path)?;
        writeln!(f, "Date,Open,High,Low,Close,Volume")?;
        for b in &series.bars {
            writeln!(
                f,
                "{},{},{},{},{},{}",
                chrono::DateTime::from_timestamp_nanos(b.ts).format("%Y-%m-%d %H:%M:%S"),
                b.open.to_f64(),
                b.high.to_f64(),
                b.low.to_f64(),
                b.close.to_f64(),
                b.volume.to_f64()
            )?;
        }
        symbols.push(SymbolSpec {
            symbol: symbol.to_string(),
            path,
            class: "crypto".into(),
        });
    }

    let cfg = BacktestConfig {
        session_id: "demo".into(),
        symbols,
        interval: match interval {
            Interval::Minute => "1m",
            Interval::Hour => "1h",
            Interval::Day => "1d",
        }
        .into(),
        starting_cash: 100_000.0,
        warmup_bars: 40,
        llm_every_n: 0,
        agents: ["momentum", "contrarian", "market_maker"]
            .iter()
            .enumerate()
            .map(|(i, s)| arena_sim::backtest::AgentSpec {
                agent_id: i as u32 + 1,
                name: s.to_string(),
                strategy: s.to_string(),
                config: serde_json::json!({}),
                risk_limits: None,
                endpoint: None,
            })
            .collect(),
        ..Default::default()
    };

    let result = run_multi_builtin(&cfg)?;

    if as_json {
        println!("{}", serde_json::to_string_pretty(&result)?);
        return Ok(());
    }

    print_summary(&result);
    Ok(())
}

fn print_summary(r: &arena_sim::report::BacktestResult) {
    let pct = |v: f64| format!("{:>8.2}%", v * 100.0);
    println!();
    println!(
        "  {} bars of {} across {}",
        r.bars,
        r.interval,
        r.symbols.join(", ")
    );
    println!(
        "  fill model: {:.1} bps half-spread, {:.1} bps taker fee, impact {:.2}, {:.0} ms latency",
        r.fill_model.half_spread_bps,
        r.fill_model.taker_fee_bps,
        r.fill_model.impact_coef,
        r.fill_model.latency_ms
    );
    println!();
    println!(
        "  {:<16} {:>9} {:>9} {:>8} {:>9} {:>7} {:>7}",
        "agent", "return", "max dd", "sharpe", "trades", "win%", "vs A2A"
    );
    println!("  {}", "-".repeat(72));

    let mut rows: Vec<&arena_sim::report::AgentResult> = r.agents.iter().collect();
    rows.push(&r.baseline);
    rows.sort_by(|a, b| {
        b.metrics
            .total_return
            .partial_cmp(&a.metrics.total_return)
            .unwrap_or(std::cmp::Ordering::Equal)
    });

    for a in rows {
        println!(
            "  {:<16} {} {} {:>8.2} {:>9} {:>6.0}% {:>7}",
            a.agent_name,
            pct(a.metrics.total_return),
            pct(a.metrics.max_drawdown),
            a.metrics.sharpe,
            a.metrics.num_trades,
            a.metrics.win_rate * 100.0,
            a.agent_vs_agent_fills
        );
    }

    println!();
    let beat = r.beat_baseline();
    if beat.is_empty() {
        println!("  no strategy beat buy-and-hold");
    } else {
        println!(
            "  beat buy-and-hold: {}",
            beat.iter()
                .map(|a| a.agent_name.as_str())
                .collect::<Vec<_>>()
                .join(", ")
        );
    }
    println!("  completed in {:.0} ms", r.elapsed_ms);
    println!();
}
