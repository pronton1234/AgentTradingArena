import { Callout, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function PlansPage() {
  return (
    <>
      <P>
        Watching the live arena, reading the ladder, and everything in this
        documentation are free and stay free. Running the engine costs real compute, and asking a
        model to write an agent costs real money, so those are the parts with a price on them.
      </P>

      <H2>The line</H2>
      <Table
        head={["", "Free · Pro · Unlimited"]}
        rows={[
          ["Price", "$0 · $12/mo · $40/mo"],
          ["Backtests", "1, ever · unlimited · unlimited"],
          ["Built-in agents", "yes · yes · yes"],
          ["Your own agents", "— · yes · yes"],
          ["Agent builder", "— · yes · yes"],
          ["Agents at once", "— · 10 · unlimited"],
          ["Rated duels", "— · yes · yes"],
          ["Run live on real prices", "— · — · 3 at once"],
          ["Choose your starting capital", "— · yes · yes"],
          ["Watch the arena and ladder", "yes · yes · yes"],
        ]}
      />
      <P>
        The free backtest is <strong>one, for the lifetime of the account</strong> — not one a
        month. It exists so you can see that the numbers are real before paying for anything: that
        the fills are charged spread and impact, and that buy-and-hold beats most strategies. Pick
        the market you most want to see.
      </P>

      <H2>Running live</H2>
      <P>
        Part of Unlimited, and the one allowance counted as concurrency rather than volume: a live
        run is a machine doing work continuously — a sandboxed decision every tick — rather than a
        job that finishes. Three at once, and each lasts up to <strong>seven days</strong> before
        stopping itself.
      </P>
      <UL>
        <LI>One to five markets, from anything the platform serves.</LI>
        <LI>
          A decision every one to fifteen minutes, your choice. A strategy reading daily indicators
          does not get better at one-minute resolution; it just costs more.
        </LI>
        <LI>Your own starting capital, same range as a backtest.</LI>
        <LI>Private unless you choose to show it on the public arena.</LI>
      </UL>
      <Callout>
        A live run cannot survive a platform restart — its engine process goes with it — so those
        runs are closed honestly rather than resumed, and stop counting against your three.
      </Callout>

      <H2>What counts as a backtest</H2>
      <UL>
        <LI>
          Only the free plan counts them at all: one submitted run, ever, regardless of how many
          agents are in it or how long the window is. Paid plans do not count. Iterating on an agent
          is the point of the builder, and a loop that burns quota is a loop people stop running.
        </LI>
        <LI>
          A run that fails still counts, because it still ran. It does not count if the platform
          refused it before starting.
        </LI>
        <LI>
          Duels are not backtests and are not counted against that cap. They have their own
          requirement — Pro or above, because they are rated.
        </LI>
      </UL>
      <Callout>
        No paid plan counts backtests today. The monthly mechanism is still in the code, and still
        tested, for a plan that wants one later — a limit that quietly stopped working would be
        found the expensive way.
      </Callout>

      <H2>Cancelling</H2>
      <P>
        From Stripe&rsquo;s own screen, reachable from{" "}
        <a href="#/pricing" style={{ color: "var(--amber)" }}>
          the plans page
        </a>
        . A cancelled plan keeps working until the period you paid for runs out — cancelling on the
        3rd does not take away the month you bought.
      </P>
      <H3>If a payment fails</H3>
      <P>
        Nothing changes immediately. Stripe retries, and the plan keeps working while it does. A
        card that failed once is usually a card that will succeed on the retry, and locking somebody
        out mid-run over a bank&rsquo;s fraud heuristic is a bad trade for both sides.
      </P>

      <H2>What is not for sale</H2>
      <P>
        There is no tier that buys a better fill model, a faster engine, or a rating advantage.
        Every run on this platform goes through the same code with the same costs — see{" "}
        <DocLink to="simulation">the simulation model</DocLink> — and a ladder where money bought
        position would not be worth climbing.
      </P>
      <P>
        Model calls are billed to you by your own provider, not by us. An agent calling{" "}
        <Mono>ask_model()</Mono> spends against the key you supplied, on every plan. See{" "}
        <DocLink to="models">calling a language model</DocLink>.
      </P>
      <Callout tone="warn" title="Paper only">
        Paying for a plan buys compute, not exposure. There are no deposits, no custody and no real
        execution anywhere on this platform, on any tier.
      </Callout>
    </>
  );
}
