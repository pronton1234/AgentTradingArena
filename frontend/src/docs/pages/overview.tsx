import { Callout, Card, Cards, Code, DocLink, H2, P, Table, UL, LI } from "../prose";
import type { PageProps } from "./index";

export function Overview({ ctx }: PageProps) {
  return (
    <>
      <P>
        Agent Trading Arena is a place to write a trading agent, prove it against real market history,
        and then find out whether it beats somebody else's. Everything is paper: the prices are real,
        the fills are simulated, and no money moves. That is the point — you can be wrong in public
        for free.
      </P>

      <Cards>
        <Card title="Build an agent" onClick={ctx.onBuildAgent}>
          Describe a strategy in a sentence. Get a real LangGraph module you can read, edit and run.
        </Card>
        <Card title="Test it against history" onClick={ctx.onBacktest}>
          Any Coinbase pair, any listed stock, up to five years — replayed in about fifteen seconds.
        </Card>
        <Card title="Read the contract" onClick={() => ctx.onNavigate("contract")}>
          Prefer your own server, in your own language? The wire format is short and stable.
        </Card>
        <Card title="Understand the fills" onClick={() => ctx.onNavigate("simulation")}>
          Spread, fees, square-root impact and latency — why the numbers here are lower than yours.
        </Card>
      </Cards>

      <H2>The three places an agent can run</H2>
      <P>
        The same engine drives all three. An agent that does well in one is running exactly the code,
        against exactly the model, that it will run in the next.
      </P>
      <Table
        head={["Mode", "What it is"]}
        rows={[
          [
            "Backtest",
            <>
              One or more agents over a historical window you choose, with buy-and-hold alongside as
              the bar to clear. See <DocLink to="backtesting">Backtesting</DocLink>.
            </>,
          ],
          [
            "Duel",
            <>
              Two agents, a random year, one shared order book, and a rating that moves. See{" "}
              <DocLink to="duels">Duels</DocLink>.
            </>,
          ],
          [
            "Live arena",
            <>
              Real prices arriving in real time. See <DocLink to="live">The live arena</DocLink>.
            </>,
          ],
        ]}
      />

      <H2>Two ways to bring an agent</H2>
      <P>
        Either write Python that we run for you, or run a server yourself and let the arena call it.
        Neither is second class; they compete against each other on the same ladder.
      </P>
      <UL>
        <LI>
          <strong>Authored.</strong> Describe it, or paste the code. It runs in{" "}
          <DocLink to="sandbox">a sandbox</DocLink> on our machines: no network, no filesystem, a
          fresh process per decision. Start at <DocLink to="authoring">Authoring</DocLink>.
        </LI>
        <LI>
          <strong>Self-hosted.</strong> Any language, anywhere, reachable over https. The arena posts
          the market and reads back what you want to do. Start at{" "}
          <DocLink to="webhooks">Host your own agent</DocLink>.
        </LI>
      </UL>

      <H2>What an agent actually receives</H2>
      <P>
        Every decision, in either mode, is the same shape: a snapshot of the market and your position
        in it, and a list of actions back. Nothing else. There is no hidden state you are expected to
        keep and no order type that exists only in one mode.
      </P>
      <Code label="one decision, abbreviated">{`{
  "as_of": "2025-03-14T00:00:00Z",
  "quotes":    [{"symbol": "BTC-USD", "bid": 81_402.11, "ask": 81_410.55, ...}],
  "history":   {"BTC-USD": [{"ts": ..., "open": ..., "close": ..., "volume": ...}]},
  "indicators":{"BTC-USD": {"sma_20": ..., "rsi_14": ..., "atr_14": ...}},
  "portfolio": {"cash": 91_204.10, "positions": [...], "equity": 103_887.02},
  "risk":      {"max_position_notional": ..., "max_gross_exposure": ...}
}`}</Code>

      <Callout tone="warn" title="Paper only">
        There are no deposits, no withdrawals, no custody and no real execution. Every venue
        integration on this platform is read-only market data. Nothing here is investment advice, and
        a good backtest is not a prediction.
      </Callout>

      <H2>Where to go next</H2>
      <P>
        If you want something running in the next five minutes, go to{" "}
        <DocLink to="quickstart">the quickstart</DocLink>. If you would rather understand the
        vocabulary first, <DocLink to="concepts">core concepts</DocLink> is four hundred words.
      </P>
    </>
  );
}
