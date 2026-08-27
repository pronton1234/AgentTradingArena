//! Talking to agents.
//!
//! The engine speaks to the Python agent service over plain HTTP with a
//! keep-alive connection. At backtest speeds this is a few hundred microseconds
//! per decision against a deterministic agent — irrelevant next to the cost of
//! the decision itself — and it buys the property that matters: the *same*
//! agent process, running the *same* graph, serves both the backtest and the
//! live arena. An agent that is fast in a backtest because it took a shortcut
//! is an agent whose backtest lied.

use crate::contract::{DecisionRequest, DecisionResponse};
use arena_core::AgentId;
use anyhow::{Context, Result};
use std::time::{Duration, Instant};

pub trait AgentClient: Send + Sync {
    /// Ask the agent for a decision. Implementations must not panic: a
    /// misbehaving agent should cost that agent its turn, never the session.
    ///
    /// `Sync` as well as `Send` because clients are wrapped: a duel puts a
    /// forfeit tracker around whatever it was given, and that decorator holds a
    /// shared reference to the client it wraps.
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse;
}

/// An agent served over HTTP by the Python LangGraph service.
pub struct HttpAgent {
    endpoint: String,
    timeout: Duration,
    agent: ureq::Agent,
}

impl HttpAgent {
    pub fn new(base_url: &str, timeout: Duration) -> Self {
        let config = ureq::Agent::config_builder()
            .timeout_global(Some(timeout))
            .build();
        Self {
            endpoint: format!("{}/decide", base_url.trim_end_matches('/')),
            timeout,
            agent: config.into(),
        }
    }

    pub fn health(&self, base_url: &str) -> Result<()> {
        let url = format!("{}/health", base_url.trim_end_matches('/'));
        self.agent
            .get(&url)
            .call()
            .with_context(|| format!("agent service not reachable at {url}"))?;
        Ok(())
    }
}

impl AgentClient for HttpAgent {
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse {
        let started = Instant::now();
        let result = (|| -> Result<DecisionResponse> {
            let mut resp = match self.agent.post(&self.endpoint).send_json(req) {
                Ok(r) => r,
                // A bare status code is nearly useless when debugging a schema
                // mismatch across a language boundary; the body says which
                // field was wrong.
                Err(ureq::Error::StatusCode(code)) => {
                    anyhow::bail!("agent service returned HTTP {code}")
                }
                Err(e) => return Err(anyhow::Error::new(e).context("posting decision request")),
            };
            let status = resp.status();
            if !status.is_success() {
                let body = resp
                    .body_mut()
                    .read_to_string()
                    .unwrap_or_else(|_| "<unreadable body>".into());
                anyhow::bail!("agent service returned HTTP {status}: {}", truncate(&body, 400));
            }
            let body: DecisionResponse = resp
                .body_mut()
                .read_json()
                .context("decoding decision response")?;
            Ok(body)
        })();

        match result {
            Ok(mut r) => {
                // Trust our own clock over the agent's self-report: the number
                // the UI shows should include transport, because in the live
                // arena that is time during which the market moved.
                r.latency_ms = started.elapsed().as_secs_f64() * 1000.0;
                r
            }
            Err(e) => {
                // A dead or slow agent forfeits its turn rather than stopping
                // the session. This is the same policy the Go layer applies to
                // third-party webhook agents.
                let mut r = DecisionResponse::hold(&format!("agent call failed: {e:#}"));
                r.error = Some(e.to_string());
                r.latency_ms = started.elapsed().as_secs_f64() * 1000.0;
                r
            }
        }
    }
}

impl HttpAgent {
    pub fn timeout(&self) -> Duration {
        self.timeout
    }
}

/// Trim a long error body to something a log line can hold.
fn truncate(s: &str, max: usize) -> String {
    if s.len() <= max {
        return s.to_string();
    }
    format!("{}… ({} bytes total)", &s[..max], s.len())
}

/// An agent that never trades. Used to measure the cost of the harness itself
/// and as a stand-in in tests.
pub struct HoldAgent;

impl AgentClient for HoldAgent {
    fn decide(&self, _req: &DecisionRequest) -> DecisionResponse {
        DecisionResponse::hold("hold agent")
    }
}

/// An agent driven by a closure. The backtest tests use this to exercise the
/// full driver without standing up a Python service.
pub struct FnAgent<F>(pub F)
where
    F: Fn(&DecisionRequest) -> DecisionResponse + Send + Sync;

impl<F> AgentClient for FnAgent<F>
where
    F: Fn(&DecisionRequest) -> DecisionResponse + Send + Sync,
{
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse {
        (self.0)(req)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::contract::{Action, Mode, PortfolioView, Reasoning, RiskLimitsView};

    fn dummy_request() -> DecisionRequest {
        DecisionRequest {
            screen: Vec::new(),
            session_id: "s".into(),
            agent_id: 1,
            agent_name: "a".into(),
            strategy: "momentum".into(),
            mode: Mode::Backtest,
            ts: 0,
            tick: 0,
            instruments: vec![],
            quotes: vec![],
            history: vec![],
            technicals: vec![],
            books: vec![],
            portfolio: PortfolioView {
                cash: 0.0,
                equity: 0.0,
                starting_cash: 0.0,
                realized_pnl: 0.0,
                unrealized_pnl: 0.0,
                gross_exposure: 0.0,
                net_exposure: 0.0,
                fees_paid: 0.0,
                positions: vec![],
            },
            open_orders: vec![],
            recent_trades: vec![],
            risk_limits: RiskLimitsView {
                max_position_notional: 0.0,
                max_gross_exposure: 0.0,
                max_order_notional: 0.0,
                max_orders_per_tick: 0,
                max_drawdown_frac: 0.0,
                price_collar_frac: 0.0,
                allow_short: false,
                allowed_symbols: vec![],
            },
            public_trades: vec![],
            leaderboard: vec![],
            strategy_notes: vec![],
            allow_llm: false,
            config: serde_json::json!({}),
        }
    }

    #[test]
    fn an_unreachable_agent_holds_instead_of_failing_the_session() {
        // Port 1 is reserved and never listening.
        let a = HttpAgent::new("http://127.0.0.1:1", Duration::from_millis(200));
        let r = a.decide(&dummy_request());
        assert!(r.error.is_some(), "the failure must be recorded, not swallowed");
        assert!(matches!(r.actions.as_slice(), [Action::Hold]));
    }

    #[test]
    fn fn_agent_passes_through() {
        let a = FnAgent(|_: &DecisionRequest| DecisionResponse {
            actions: vec![Action::Hold],
            reasoning: Reasoning {
                thesis: "test".into(),
                ..Default::default()
            },
            ..Default::default()
        });
        assert_eq!(a.decide(&dummy_request()).reasoning.thesis, "test");
    }
}

/// Sends each agent's decisions to whichever service serves it.
///
/// A duel usually mixes kinds: a built-in strategy from the Python service on
/// one side and a stranger's sandboxed code on the other. The engine's per-bar
/// loop takes a single client, so routing happens here rather than by
/// threading a client through every call site — the request already carries the
/// agent id, which is all the routing needs.
pub struct RoutingAgent {
    routes: std::collections::HashMap<AgentId, Box<dyn AgentClient>>,
    fallback: Box<dyn AgentClient>,
}

impl RoutingAgent {
    pub fn new(fallback: Box<dyn AgentClient>) -> Self {
        Self {
            routes: std::collections::HashMap::new(),
            fallback,
        }
    }

    pub fn route(mut self, agent: AgentId, client: Box<dyn AgentClient>) -> Self {
        self.routes.insert(agent, client);
        self
    }
}

impl AgentClient for RoutingAgent {
    fn decide(&self, req: &DecisionRequest) -> DecisionResponse {
        self.routes
            .get(&req.agent_id)
            .unwrap_or(&self.fallback)
            .decide(req)
    }
}
