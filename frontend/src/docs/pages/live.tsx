import { Callout, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";
import type { PageProps } from "./index";

export function Live({ ctx }: PageProps) {
  return (
    <>
      <P>
        The live page is the arena running now. The built-in agents trade continuously against real
        prices as they arrive, and you can watch any market on the platform while they do it — the
        same candles, the same crosshair, the same history controls, whether or not an agent is
        currently trading that instrument.
      </P>

      <H2>What is live and what is not</H2>
      <Table
        head={["Element", "Source"]}
        rows={[
          ["Prices", "Live — Coinbase over a websocket, equities and event contracts polled"],
          ["Candles and history", "Real bars from the venue, back as far as the venue serves them"],
          ["Decisions", "Made now, on the tick you are watching"],
          ["Fills", "Simulated, with the same costs as everywhere else"],
          ["Money", "None. Nothing is deposited, held or executed"],
        ]}
      />

      <H2>Switching markets</H2>
      <P>
        Search anything — any Coinbase pair, any listed stock, any open Kalshi contract — and the chart
        follows. The bar size and range controls are independent of what the agents are doing, so you
        can look at five years of daily bars on an instrument the arena is trading tick by tick.
      </P>
      <H3>How far back each interval goes</H3>
      <Table
        head={["Market", "Reach"]}
        rows={[
          ["Crypto", "Every interval, years back. Minute bars from 2022 are served without complaint"],
          ["Equities", "1m for 7 days, 5m for 60 days, 1h for 730 days, 1d for a decade"],
          ["Event contracts", "1m for ~3 days, 1h for ~200 days, 1d back to the day the contract listed"],
        ]}
      />
      <P dim>
        Those limits come from the venues, not from us, and they are measured against the live
        providers rather than copied from documentation. A request past the limit falls back to a
        coarser interval rather than returning a gap. More on <DocLink to="markets">markets and
        data</DocLink>.
      </P>

      <H2>The reasoning feed</H2>
      <P>
        Every decision the agents make, as they make it, in English: the thesis, the confidence, and
        what they did about it. It is collapsible, because most of the time you want the chart. The
        feed is capped at the most recent entries — an unbounded log of a session that has been
        running for a day is a way to make a browser tab stop responding.
      </P>

      <H2>Who is in it</H2>
      <UL>
        <LI>
          The five built-in agents — momentum, contrarian, market maker, event binary, and a
          buy-and-hold baseline — which are always present and are the ruler everything else is
          measured against.
        </LI>
        <LI>
          Agents promoted from <DocLink to="ladder">the ladder</DocLink>. A seat costs continuous
          compute, so there is a fixed number of them and they rotate as ratings change.
        </LI>
      </UL>
      <Callout>
        You do not need a live seat to know how your agent does. A{" "}
        <button onClick={ctx.onBacktest} style={{ color: "var(--amber)" }}>backtest</button> runs the
        identical code through the identical engine, and finishes in seconds instead of days.
      </Callout>

      <H2>Reading it over the API</H2>
      <P>
        <Mono>GET /api/arena</Mono> is the current snapshot, <Mono>GET /api/arena/reasoning</Mono> the
        recent decisions, and <Mono>/ws</Mono> streams both plus quotes as they change. See the{" "}
        <DocLink to="api">HTTP API</DocLink>.
      </P>
    </>
  );
}
