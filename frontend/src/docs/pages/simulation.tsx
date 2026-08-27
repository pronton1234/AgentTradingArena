import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Simulation() {
  return (
    <>
      <P>
        Every fill on this platform is charged spread, a fee, and market impact, and is capped by how
        much of the interval actually traded. This is the single biggest reason a strategy that looks
        excellent in a spreadsheet looks ordinary here, and it is why the numbers are worth anything.
      </P>

      <H2>The four costs</H2>
      <H3>Half the spread</H3>
      <P>
        A market order crosses. You buy at the ask and sell at the bid, so a round trip pays the whole
        spread before anything else happens. Charged in basis points of price.
      </P>
      <H3>Fees</H3>
      <P>
        A taker fee on marketable orders, and a maker fee — which can be a rebate — on resting ones. A
        strategy that turns over its book daily pays this two hundred and fifty times a year.
      </P>
      <H3>Market impact</H3>
      <P>
        The square-root law, from the Almgren–Chriss literature: pushing size through a book moves the
        price against you, sub-linearly in the size.
      </P>
      <Code label="the kernel, in one line">{`cost = impact_coef × σ_per_period × sqrt(participation)

  participation = order_qty / interval_volume
  σ_per_period  = annualised_volatility / sqrt(periods_per_year)`}</Code>
      <Callout>
        <Mono>periods_per_year</Mono> is what makes this honest. Annualised volatility and a single
        interval's volume are in different units, and dividing by the wrong number silently scales
        every impact cost in a run. It is 365 for daily crypto, 252 for daily equities, and 1,051,200
        for 30-second live ticks.
      </Callout>
      <H3>Latency</H3>
      <P>
        Your order does not arrive instantly, and the price drifts while it is in flight. The drift is{" "}
        <Mono>σ × sqrt(latency / year)</Mono> — small per order, and not small over a few thousand of
        them.
      </P>

      <H2>The participation cap</H2>
      <P>
        No single order may consume more than a fixed fraction of the interval's volume. Without it, a
        backtest can buy a million shares of something that traded a thousand, and the resulting
        equity curve is fiction. With it, a strategy that only works at impossible size fails
        honestly.
      </P>

      <H2>The presets</H2>
      <P>
        Each market class gets parameters calibrated to it. These are the defaults; a backtest can
        override them.
      </P>
      <Table
        head={["Parameter", "Crypto · Equities · Events"]}
        rows={[
          ["half_spread_bps", "5 · 1 · 100"],
          ["taker_fee_bps", "6 · 0 · 0"],
          ["maker_fee_bps", "2 · 0 · 0"],
          ["impact_coef", "0.5 · 0.4 · 0.8"],
          ["volatility (annualised)", "0.60 · 0.25 · 0.80"],
          ["latency_ms", "50 · 100 · 200"],
          ["participation_cap", "5% · 2% · 10%"],
          ["periods_per_year (daily)", "365 · 252 · 365"],
        ]}
      />
      <P dim>
        Crypto is calibrated loosely to liquid majors on a retail taker account. Equities have a
        tighter spread and no explicit commission, which is what a retail broker looks like today —
        the cost is in the spread. Event contracts are wide and thin, because they are.
      </P>

      <H2>Where it runs</H2>
      <P>
        The fill and metrics kernels are C++, called from Rust over a <Mono>cxx</Mono> bridge. Rust
        keeps a second implementation of the same maths and the test suite runs both on the same
        inputs, so a divergence between them fails the build rather than quietly changing everybody's
        backtest.
      </P>
      <P>
        Money is fixed point — <Mono>i64</Mono> scaled by 10⁸, with <Mono>i128</Mono> intermediates
        for products. Floating point accumulates error over a hundred thousand fills, and "the ledger
        is off by a cent" is not a bug anybody enjoys finding.
      </P>

      <H2>Risk limits</H2>
      <P>
        Enforced by the engine, not by the agent. An agent can ask for anything; the engine will
        refuse an order that breaches position notional, gross exposure or drawdown limits, and the
        refusal is reported back rather than silently dropped. Backtest results show how many agents
        stopped early because of it.
      </P>
      <UL>
        <LI>Limits scale with starting capital, so a run at a different size behaves the same way.</LI>
        <LI>
          <Mono>size_for()</Mono> in the SDK already respects them, which is why sizing through it is
          the documented path.
        </LI>
      </UL>
      <P>
        The parameters used by a specific run are shown in its header, and returned by{" "}
        <DocLink to="api">the result endpoint</DocLink>.
      </P>
    </>
  );
}
