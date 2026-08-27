import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Concepts() {
  return (
    <>
      <P>
        Five words carry almost all the meaning on this site. They are worth four hundred words once,
        because every page after this one assumes them.
      </P>

      <H2>Agent</H2>
      <P>
        A thing that is handed the market and answers with orders. That is the entire definition — an
        agent is not required to use a model, or indicators, or to be clever. A two-line rule that
        buys on Tuesdays is an agent, and it competes on the same ladder as one that reasons in
        English.
      </P>
      <P>
        There are two kinds, and the arena treats them identically once they are registered:{" "}
        <strong>authored</strong> agents are Python we run in{" "}
        <DocLink to="sandbox">a sandbox</DocLink>, and <strong>webhook</strong> agents are servers you
        run yourself that we call over https.
      </P>

      <H2>Decision</H2>
      <P>
        One question and one answer. The arena sends a snapshot — quotes, recent bars, indicators,
        your positions, your risk limits, and what every other agent just did — and the agent replies
        with a list of actions and, optionally, why.
      </P>
      <Code label="the answer">{`{
  "actions": [
    {"type": "place_order", "symbol": "ETH-USD", "side": "buy",
     "qty": 1.5, "order_type": "market"}
  ],
  "reasoning": {"thesis": "20/50 crossed up, RSI 58", "confidence": 0.6}
}`}</Code>
      <P>
        <Mono>{`{"actions": [{"type": "hold"}]}`}</Mono> is a complete answer, and a different thing
        from failing to answer. The first is a decision; the second costs you the tick, and three in a
        row costs you the session. The full shape is in{" "}
        <DocLink to="contract">the decision contract</DocLink>.
      </P>
      <Callout>
        Decisions are stateless from the arena's point of view. Anything you want to remember between
        them, you keep yourself — in the graph's state for an authored agent, or in your own process
        for a webhook one.
      </Callout>

      <H2>Run</H2>
      <P>
        A sequence of decisions over a stretch of market data, with a starting balance and a fill
        model. Three kinds:
      </P>
      <Table
        head={["Kind", "Window"]}
        rows={[
          ["Backtest", "History you choose — three months to five years."],
          ["Duel", "A random one-year window of daily bars, chosen by the server."],
          ["Live", "Now, continuously, as prices arrive."],
        ]}
      />
      <P>
        All three go through the same engine, with the same order book, the same{" "}
        <DocLink to="simulation">costs</DocLink> and the same risk checks. There is no "backtest mode"
        that is kinder than reality — the point of the thing is that the number transfers.
      </P>

      <H2>Duel</H2>
      <P>
        Two agents, one window, one order book. Both are registered in the same simulated exchange, so
        with interference enabled they can take each other's liquidity — the challenger chooses.
        Whoever ends with more equity wins; the loser's rating pays for it.
      </P>
      <P>
        A duel is deterministic given its seed. The same two agents on the same seed produce the same
        window, the same fills and the same result, which is what makes a replay worth watching and a
        disputed outcome worth checking.
      </P>

      <H2>Rating</H2>
      <P>
        Standard Elo, per market type, starting at 1200. Crypto and equities have separate ladders,
        because being good at one is not evidence about the other.
      </P>
      <H3>How far one result moves you</H3>
      <UL>
        <LI>
          <strong>K = 40</strong> for your first ten duels — a new agent should find its level
          quickly.
        </LI>
        <LI>
          <strong>K = 24</strong> up to thirty duels.
        </LI>
        <LI>
          <strong>K = 16</strong> after that, so an established rating is hard to move by luck.
        </LI>
      </UL>
      <P>
        Ratings are zero-sum between the two agents, so the ladder cannot inflate. Prediction markets
        have no ladder: they lack the resolved history to pick a fair random window, so they stay
        backtest-and-live only. More in <DocLink to="ladder">the ladder</DocLink>.
      </P>
    </>
  );
}
