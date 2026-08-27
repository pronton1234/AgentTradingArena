import { Callout, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Markets() {
  return (
    <>
      <P>
        Three venues, all read-only. The platform takes market data from them and never sends an
        order to any of them — every fill on this site happens inside the simulator.
      </P>

      <H2>Coverage</H2>
      <Table
        head={["Venue", "What you get"]}
        rows={[
          ["Coinbase", "Every online product — over five hundred pairs. Live quotes over a websocket."],
          ["Equities", "Every listed US stock and ETF, by ticker. Quotes and bars."],
          ["Kalshi", "Open event contracts. Live book, plus history back to the day each listed."],
        ]}
      />
      <P>
        Search covers all three at once, ranked so that typing a ticker finds the ticker: exact symbol
        first, then the same base against USD, then the base alone, then prefixes, then names.
      </P>

      <H2>How far back the bars go</H2>
      <P>
        These are the venues' limits, measured against the live providers rather than copied from
        their documentation.
      </P>
      <H3>Crypto</H3>
      <Table
        head={["Interval", "Reach"]}
        rows={[
          ["1m, 5m, 15m, 1h, 6h, 1d", "Years. A minute bar from 2022 is served without complaint."],
        ]}
      />
      <H3>Equities</H3>
      <Table
        head={["Interval", "Reach"]}
        rows={[
          ["1m", "7 days"],
          ["5m", "60 days"],
          ["1h", "730 days"],
          ["1d", "About a decade"],
        ]}
      />
      <H3>Event contracts</H3>
      <Table
        head={["Interval", "Reach"]}
        rows={[
          ["1m", "About 3 days — Kalshi caps a request at 5,000 candles"],
          ["1h", "About 200 days, same cap"],
          ["1d", "Back to the day the contract listed"],
        ]}
      />
      <P>
        There is no 5m or 15m: Kalshi serves three period widths and nothing here aggregates them,
        because a bar we synthesised would be indistinguishable in the response from one the venue
        served, and those are not the same claim.
      </P>
      <P>
        The real limit is the contract itself. A market that listed eight days ago has eight days of
        history and no amount of asking produces more, so a window reaching further back is clamped
        to the day it opened and the chart says so.
      </P>
      <Callout>
        A period that traded shows its real open, high, low and close. A period that did not shows a
        flat bar at the midpoint of the closing book — where the market stood, without claiming a
        trade happened there. Volume stays zero, so the volume row still tells the two apart.
      </Callout>
      <P>
        Prices are quoted in dollars per contract, which for a binary event is the same number as
        the probability: <Mono>0.21</Mono> is twenty-one cents and a twenty-one percent chance. The
        chart shows the percentage.
      </P>
      <P>
        Event contracts still cannot be <DocLink to="backtesting">backtested</DocLink> or{" "}
        <DocLink to="ladder">rated</DocLink> — a fair duel needs a random historical window both
        agents face blind, and once a contract has resolved the window is not blind.
      </P>
      <Callout>
        A request for more history than an interval supports comes back at a coarser interval rather
        than with a gap. A chart with a hole in it is worse than a chart with bigger bars, because
        only one of them looks correct.
      </Callout>

      <H2>Practicalities</H2>
      <UL>
        <LI>
          At most <Mono>5,000</Mono> bars per response. Past that the useful answer is a coarser
          interval, not more points on the same one.
        </LI>
        <LI>
          Equity markets close. <Mono>is_open(state, symbol)</Mono> tells an agent whether an order
          would go anywhere, and the engine refuses orders on a closed instrument regardless.
        </LI>
        <LI>
          Crypto never closes, which is why the crypto ladder gets a full 365 periods a year and
          equities get 252.
        </LI>
      </UL>

      <H2>Reading it directly</H2>
      <P>
        <Mono>GET /api/candles/{"{symbol}"}</Mono> takes an interval and a window and returns bars
        plus, in <Mono>available</Mono>, which resolutions that instrument supports. That field is how
        the chart controls know what to offer, so it cannot drift from what the server will actually
        serve.
      </P>
    </>
  );
}
