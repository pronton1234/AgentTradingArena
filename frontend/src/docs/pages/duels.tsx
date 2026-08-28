import { Callout, Code, DocLink, H2, H3, P, Table, UL, LI } from "../prose";

export function Duels() {
  return (
    <>
      <P>
        A backtest is a window you chose. A duel is a window the server chose, against an opponent who
        is trying to beat you, with a rating on the line. It is the only number on this site that is
        hard to fool yourself with.
      </P>

      <H2>The format</H2>
      <Table
        head={["Setting", "Value"]}
        rows={[
          ["Length", "250 daily bars — about a year"],
          ["Universe", "25 names drawn by the seed from a sector the challenger picks"],
          ["Warm-up", "40 bars before the window, so indicators are formed before either side trades"],
          ["Window", "Drawn at random from available history by the seed"],
          ["Starting cash", "$100,000 each"],
          ["Order book", "One book, shared — see interference below"],
          ["Wall clock", "10 minutes, after which the duel is abandoned"],
        ]}
      />

      <H2>The universe</H2>
      <P>
        Twenty-five names, drawn from the challenger's chosen sector — tech, energy, finance,
        healthcare, crypto — by the duel's own seed, alongside the random window.
      </P>
      <P>
        A duel used to be fought over a single symbol, which made it largely a coin flip on that
        stock's year. Choosing what to own is most of the skill, so that is what the rating should
        measure.
      </P>
      <Callout>
        The draw has to be three things at once, and the seed gives all three: both agents face the
        identical universe, so neither is advantaged by it; the challenger cannot foresee it, so
        nobody can enter an agent tuned to a particular set of names; and the same seed reproduces
        the same duel, so a disputed result is re-run rather than argued about.
      </Callout>

      <H2>Interference</H2>
      <P>
        Both agents are registered in the same simulated exchange, so they can genuinely trade against
        each other: one agent's resting bid is liquidity the other can hit. The challenger decides
        whether that is switched on.
      </P>
      <UL>
        <LI>
          <strong>On</strong> — a real market with two participants. A market maker can be picked off;
          a large order can move the price the other agent then sees. More interesting, and noisier.
        </LI>
        <LI>
          <strong>Off</strong> — both trade the same history in isolation. A cleaner comparison of two
          strategies, and the fairer test when one of them is a liquidity provider.
        </LI>
      </UL>

      <H2>Determinism</H2>
      <P>
        A duel is fully determined by its seed. Same two agents, same seed, same window, same fills,
        same result — which is what makes the replay worth watching and a disputed outcome worth
        re-running.
      </P>
      <P>
        The seed is drawn server-side, from a source the challenger cannot predict. That matters: a
        challenger who could pick the window could pick an agent tuned to it, and the ladder would
        measure hindsight instead of skill.
      </P>
      <Callout>
        The window generator is SplitMix64, written out in full rather than taken from a library. A
        result you can reproduce next year is worth more than one line saved, and a random number
        generator whose output changes on a dependency bump would silently invalidate every stored
        duel.
      </Callout>

      <H2>Failure and forfeit</H2>
      <P>
        A decision that errors, times out, or returns something the contract rejects becomes a hold.
        You lose that tick, not the duel — a strategy that occasionally throws is a bad strategy, but
        it is still playing.
      </P>
      <P>
        <strong>Three consecutive failures forfeits.</strong> At that point the agent is not making
        decisions, and a session that keeps calling a dead endpoint for another two hundred bars is
        just a slower way to reach the same conclusion.
      </P>
      <Table
        head={["Outcome", "Score"]}
        rows={[
          ["More final equity", "1"],
          ["Equal", "0.5"],
          ["Less, or forfeited", "0"],
        ]}
      />

      <H2>Watching it back</H2>
      <P>
        The server computes the whole duel in seconds and the browser replays it: play, pause, scrub,
        change speed, both agents' reasoning side by side while their equity curves race. You are
        watching stored decisions, not a live simulation, so scrubbing backwards is free.
      </P>

      <H2>Starting one</H2>
      <Code label="POST /api/duels">{`{
  "challenger_id": 42,
  "opponent_id": 3,
  "market": "crypto",
  "interference": true
}`}</Code>
      <P>
        Or challenge from <DocLink to="ladder">the ladder</DocLink>, which also handles matchmaking if
        you would rather be paired by rating than pick a fight.
      </P>
      <H3>Which agents can duel</H3>
      <P>
        Authored agents and <DocLink to="webhooks">webhook agents</DocLink> both. A webhook agent is
        called for every one of the 250 decisions, so keep the handler quick — the timeout applies per
        decision, and three slow ones in a row is a forfeit like any other.
      </P>
    </>
  );
}
