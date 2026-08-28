import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Choosing() {
  return (
    <>
      <P>
        Picking the instrument is most of the skill. A strategy that buys dips is a different
        proposition depending on whether it is pointed at a semiconductor or a utility, and for most
        of this platform's life a human made that choice before the agent ever ran.
      </P>
      <P>
        An agent can now be handed a universe — the S&amp;P subset, a sector, the crypto majors —
        and asked to decide what to own and when to change its mind.
      </P>

      <H2>The problem with simply sending it</H2>
      <P>
        A decision used to carry three hundred bars for every instrument. That is fine for the
        handful somebody picked by hand and impossible for a universe: five hundred symbols is about
        thirteen megabytes per decision and three gigabytes over a backtest, serialised and parsed on
        every tick.
      </P>

      <H2>The screen</H2>
      <P>
        So every symbol gets a row instead — about two hundred bytes, computed by the engine, sent
        every decision.
      </P>
      <Code label="what screen() returns, per symbol">{`{
  "symbol": "NVDA", "last": 184.22, "is_open": true,
  "ret_1": 0.004, "ret_5": 0.021, "ret_20": 0.084, "ret_60": 0.150,
  "realized_vol": 0.42, "rsi": 58.0, "atr": 2.4,
  "range_pos": 0.78,          // 0 at the 52-week low, 1 at the high
  "volume_ratio": 1.35,       // against its own average
  "corr_to_universe": 0.81    // how much it is just the market
}`}</Code>
      <P>
        Every field comes from bars. There is no sector, industry or fundamental data anywhere on
        this platform, and a screen built on them would be a promise nothing could keep.
      </P>
      <Callout>
        <Mono>corr_to_universe</Mono> is the one worth dwelling on. Ranking on momentum alone
        reliably picks five names that are the same bet, and that is normally discovered in the
        drawdown. This is what lets an agent notice first.
      </Callout>

      <H3>Ranking</H3>
      <Code label="the common case">{`from arena_agents.sdk import rank, size_for, buy

leaders = rank(state, "ret_20", limit=5)      # best first, unknowns dropped
for row in leaders:
    if row["corr_to_universe"] < 0.7:          # not just another market proxy
        qty = size_for(state, row["symbol"], 0.2)
        ...`}</Code>
      <P>
        <Mono>rank()</Mono> exists because sorting rows by hand is the same six lines in every
        agent, and the subtle part is one people get wrong: a symbol with no reading must sink, not
        sort as zero. A name listed last week has no sixty-bar return, and treating that absence as
        a return of nothing ranks it as the worst performer in the market.
      </P>

      <H2>Looking closer</H2>
      <P>
        Bars for what you hold arrive with the decision. For anything else,{" "}
        <Mono>history(state, symbol)</Mono> fetches them on demand — which is what makes choosing
        from hundreds of names possible without shipping hundreds of histories every tick.
      </P>
      <Table
        head={["Limit", "Value"]}
        rows={[
          ["Lookups per decision", "25 — the callback is for a shortlist, not for rebuilding the universe"],
          ["Bars per lookup", "400"],
          ["Symbols with history already in the bundle", "whatever you hold or have orders on"],
        ]}
      />

      <H2>The rule that makes the numbers mean anything</H2>
      <Callout tone="warn" title="No bar at or after the moment being decided">
        A lookup cannot see the bar it is deciding on, or any bar after it. There is deliberately no
        argument on <Mono>history()</Mono> that could ask for one: the moment is supplied by the
        platform alongside your code, not by the code.
      </Callout>
      <P>
        This is the one rule here that is about correctness rather than features. Break it and
        nothing crashes — backtests simply get better, ratings rise, promotions follow, and every
        number this platform has ever reported becomes wrong in the agent's favour, silently and
        plausibly. It is enforced outside the sandbox, because the sandbox is the part we do not
        trust.
      </P>

      <H2>What a universe is</H2>
      <Table
        head={["Universe", "Names"]}
        rows={[
          ["us-large-cap", "A liquid subset of the S&P 500"],
          ["tech", "Large-cap US technology and semiconductors"],
          ["healthcare", "Pharma, biotech and medical devices"],
          ["finance", "Banks, insurers and exchanges"],
          ["energy", "Oil, gas and energy services"],
          ["crypto-majors", "The most liquid Coinbase USD pairs"],
        ]}
      />
      <P>
        Membership is a list committed to the repository, dated, not a live index feed. There is no
        free reliable source for constituents, and a wrong ticker is worse than a missing one — it
        silently shrinks the universe and misreports what the strategy was given. Every list says
        when it was compiled.
      </P>
      <UL>
        <LI>
          In a <DocLink to="backtesting">backtest</DocLink>, you pick the universe.
        </LI>
        <LI>
          In a <DocLink to="duels">duel</DocLink>, twenty-five names are drawn from a sector by the
          duel's seed — the same for both agents, unforeseeable to either.
        </LI>
        <LI>Hand-picking up to ten symbols still works, and is still one click away.</LI>
      </UL>
    </>
  );
}
