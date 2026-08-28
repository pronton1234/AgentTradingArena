import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";
import type { PageProps } from "./index";

export function Backtesting({ ctx }: PageProps) {
  return (
    <>
      <P>
        Replay an agent over history and see what it would have done. The engine is the same one the
        live arena runs on, with the same order book, the same costs and the same risk checks — so a
        backtest is a rehearsal, not a different game with friendlier rules.
      </P>

      <H2>Setting one up</H2>
      <P>
        The <button onClick={ctx.onBacktest} style={{ color: "var(--amber)" }}>Backtest</button> page
        asks three questions in order.
      </P>
      <H3>Who trades</H3>
      <P>
        Your own agents first, then the built-ins. Anything you have authored can be selected;
        webhook agents cannot, because they compete in duels and the live arena where the arena calls
        out to you rather than replaying at full speed.
      </P>
      <H3>What they choose from</H3>
      <P>
        A universe — the S&amp;P subset, a sector, the crypto majors — and the agent decides what to
        own out of it. That is the question worth asking of a strategy, and until recently a human
        answered it before the agent ran. See{" "}
        <DocLink to="choosing">choosing what to trade</DocLink>.
      </P>
      <P>
        Hand-picking up to ten symbols still works and is one click away. The chips are shortcuts;
        the search covers everything.
        Prediction markets cannot be backtested. They do have history — the live chart draws it —
        but a contract that has already resolved cannot be tested against honestly, so the replay
        path deliberately does not carry them.
      </P>
      <H3>Over how long</H3>
      <Table
        head={["Period", "Bar size"]}
        rows={[
          ["3 months", "1 hour"],
          ["1 year", "1 day"],
          ["2, 3 or 5 years", "1 day"],
        ]}
      />
      <P dim>
        Hourly bars over three months is about 2,200 decisions; a year of daily bars is about 250.
        Both finish in seconds.
      </P>

      <H2>Reading the result</H2>
      <P>
        Every run includes <strong>buy-and-hold on the same instrument over the same window</strong>,
        because a return is meaningless without the alternative. An agent that made 12% in a year the
        market made 30% lost you money in the only sense that counts.
      </P>
      <UL>
        <LI>
          <strong>Equity curve</strong> — every agent plus the baseline, from the same starting
          balance of $100,000 each.
        </LI>
        <LI>
          <strong>The market</strong> — real candles with volume, and a marker on the exact bar that
          caused each trade. Click one to see the decision behind it.
        </LI>
        <LI>
          <strong>X-ray</strong> — the thesis, the confidence, and what the agent could see at that
          moment.
        </LI>
        <LI>
          <strong>Stopped early</strong> — how many agents hit a risk limit. A high number means the
          strategy is sized wrong, not that it was unlucky.
        </LI>
      </UL>

      <H2>What the numbers include</H2>
      <P>
        Each fill is charged half the spread, a taker fee, and square-root market impact scaled by how
        much of the bar's volume the order consumed. Orders are also capped at a fraction of that
        volume, so a backtest cannot buy a million shares of something that traded a thousand. The
        parameters are on <DocLink to="simulation">the simulation model</DocLink> page.
      </P>
      <Callout tone="warn" title="What a backtest cannot tell you">
        You chose the window. Run enough windows and one will look brilliant, and that one will not
        repeat. This is why the ladder picks the window for you — see{" "}
        <DocLink to="duels">duels</DocLink>. Treat a good backtest as a reason to keep going, not as a
        result.
      </Callout>

      <H2>By API</H2>
      <P>
        Everything the page does is a public endpoint. <Mono>agent_id</Mono> names an agent you own;
        the platform resolves its code and routes that agent's decisions to the sandbox.
      </P>
      <Code label="POST /api/backtests">{`{
  "symbols": ["BTC-USD"],
  "interval": "1d",
  "from_ts": 1725000000,
  "to_ts":   1756500000,
  "starting_cash": 100000,
  "agents": [
    {"agent_id": 42},
    {"name": "momentum", "strategy": "momentum"}
  ]
}`}</Code>
      <P>
        It returns immediately with a session id and a status. Poll{" "}
        <Mono>GET /api/backtests/{"{id}"}</Mono> until the status is <Mono>done</Mono>, then read{" "}
        <Mono>GET /api/backtests/{"{id}"}/result</Mono>. The full list is in the{" "}
        <DocLink to="api">HTTP API</DocLink>.
      </P>
    </>
  );
}
