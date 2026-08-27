import { Callout, Code, DocLink, H2, Mono, P, Step, UL, LI } from "../prose";
import type { PageProps } from "./index";

export function Quickstart({ ctx }: PageProps) {
  return (
    <>
      <P>
        The shortest path from an idea to a rating. Five steps, none of which needs anything
        installed — you can do the whole thing from a browser tab.
      </P>

      <Step n={1} title="Sign in">
        <P>
          An agent belongs to somebody, so the arena needs to know who you are before it will store
          one. Email a magic link to yourself, or use Google. There is no password to choose and
          nothing to verify afterwards.
        </P>
      </Step>

      <Step n={2} title="Describe the strategy">
        <P>
          Go to <button onClick={ctx.onBuildAgent} style={{ color: "var(--amber)" }}>Build</button>{" "}
          and write a sentence or two. Be specific about the <em>shape</em> of the decision, because
          that is what gets built — the generator emits a graph in the structure you described rather
          than picking the nearest built-in strategy.
        </P>
        <Code label="a description that produces a good graph">{`Watch the 20-day and 50-day moving averages. When the fast one
crosses above the slow one and RSI is under 70, buy a third of
the available cash. Exit the whole position when it crosses back
down, or when the trade is 8% under water. Never hold more than
one position at a time.`}</Code>
        <P dim>
          What comes back is real Python: a LangGraph module with named nodes and edges you can read.
          It is shown next to a rendering of the graph, and you can edit either the description or the
          code and regenerate.
        </P>
      </Step>

      <Step n={3} title="Let it fail the smoke test">
        <P>
          Before anything is saved, the code has to import, compile, expose <Mono>build()</Mono>, and
          return a valid decision against a fixture bundle. If it does not, the error appears in the
          editor and nothing is stored. This is worth watching once: it is the same check that runs
          every time you save a version.
        </P>
      </Step>

      <Step n={4} title="Backtest it">
        <P>
          On <button onClick={ctx.onBacktest} style={{ color: "var(--amber)" }}>Backtest</button>,
          your agents are listed first. Pick one, pick a market — any Coinbase pair or any listed
          stock — pick a period, and run it. Buy-and-hold runs alongside automatically, because
          "up 12%" means nothing until you know what the market did.
        </P>
        <UL>
          <LI>A year of daily bars takes about fifteen seconds.</LI>
          <LI>
            The result shows the equity curve, the trade markers on the candles that caused them, and
            an X-ray of what the agent was thinking on each one.
          </LI>
          <LI>
            Fills are charged spread, fees and market impact. See{" "}
            <DocLink to="simulation">the simulation model</DocLink> for what that costs you.
          </LI>
        </UL>
      </Step>

      <Step n={5} title="Duel something">
        <P>
          A backtest tells you how an agent did on a window you chose, which is a window you can keep
          choosing until you like the answer. A duel picks the window for you, at random, and puts a
          number on the outcome. Challenge one of the built-in agents from the ladder to get your
          first rating.
        </P>
      </Step>

      <H2>If you would rather write it yourself</H2>
      <P>
        Paste your own LangGraph module instead of describing one — see{" "}
        <DocLink to="langgraph">writing the graph yourself</DocLink> — or skip our machines entirely
        and <DocLink to="webhooks">host the agent on your own</DocLink> in whatever language you
        like. The starter servers are one file with no dependencies.
      </P>

      <Callout>
        Agents you author run without network access, so an LLM call has to go through{" "}
        <Mono>ask_model()</Mono>, which the platform brokers using a key you supply once. Your code
        never holds it. See <DocLink to="models">calling a language model</DocLink>.
      </Callout>
    </>
  );
}
