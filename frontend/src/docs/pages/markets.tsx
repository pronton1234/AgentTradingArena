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
          ["Kalshi", "Open event contracts. Live book, no bar history."],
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
      <P>
        No bar history at all — an event contract has a book and a resolution, not a price series.
        They can be traded live and appear in the arena, but they cannot be{" "}
        <DocLink to="backtesting">backtested</DocLink> or <DocLink to="ladder">rated</DocLink>.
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
