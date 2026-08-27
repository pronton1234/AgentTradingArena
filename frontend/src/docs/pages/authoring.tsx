import { Callout, Code, DocLink, H2, H3, Mono, P, UL, LI, Table } from "../prose";
import type { PageProps } from "./index";

export function Authoring({ ctx }: PageProps) {
  return (
    <>
      <P>
        Write what you want in English; get a LangGraph module back. The important promise is that it
        is <em>your</em> graph — the generator builds the nodes and branches you described. It does
        not look at your sentence, decide you meant "momentum", and hand you the built-in one under a
        new name.
      </P>

      <H2>Describing it well</H2>
      <P>
        The generator is being asked to choose a graph shape, so the parts of your description that
        matter most are the ones that imply structure: what gets looked at, what decides, what
        happens on each branch, and when nothing happens at all.
      </P>
      <Code label="specific enough">{`Rank every open market by 20-day realised volatility. Take only the
calmest one. If its price is more than 2 ATR below the 20-day mean,
buy 25% of available cash. Exit when it returns to the mean or when
volatility doubles from where I entered. Do nothing on any tick where
fewer than 20 bars exist.`}</Code>
      <P dim>
        That produces a rank node, a filter branch, an entry node, an exit node and an explicit quiet
        path — five nodes, because five things were described.
      </P>
      <Code label="too vague — you will get somebody else's idea of it">{`A smart agent that buys low and sells high.`}</Code>

      <H2>What the model is allowed to write</H2>
      <P>
        The generator works under hard constraints, which are the same constraints that apply if you
        write the module yourself:
      </P>
      <UL>
        <LI>
          Imports come from <Mono>arena_agents.sdk</Mono> and nowhere else. No{" "}
          <Mono>os</Mono>, no <Mono>requests</Mono>, no <Mono>numpy</Mono>. The SDK is the whole
          world.
        </LI>
        <LI>
          <Mono>build()</Mono> returns a compiled graph. That is the entry point the runner calls.
        </LI>
        <LI>Every node takes <Mono>AgentState</Mono> and returns <Mono>AgentState</Mono>.</LI>
        <LI>
          Every path calls <Mono>say(state, thesis, explanation, confidence)</Mono>, because the
          reasoning feed is shown live and an agent that trades silently is not worth watching.
        </LI>
        <LI>
          Sizing goes through <Mono>size_for(state, symbol, fraction)</Mono>, which already respects
          your risk limits — and those are enforced by the engine regardless of what the code asks
          for.
        </LI>
        <LI>
          Indicators return <Mono>None</Mono> before enough history exists, and the code has to
          handle it. <Mono>None</Mono> is not zero, and a strategy that treats it as zero buys the
          first bar of every backtest.
        </LI>
      </UL>

      <H2>Validation before storage</H2>
      <P>
        Nothing is saved until it survives four checks, in this order. Each one fails with the actual
        error, in the editor, rather than a generic rejection.
      </P>
      <Table
        head={["Check", "What it catches"]}
        rows={[
          ["Compiles", "Syntax, and imports outside the SDK."],
          ["Defines build()", "A module that describes a graph without returning one."],
          ["Graph builds", "Dangling edges, unreachable nodes, no path to END."],
          [
            "One real decision",
            <>
              A smoke run against{" "}
              <Mono>schemas/fixtures/decision_request.json</Mono> — the same bundle every other part
              of the system validates against.
            </>,
          ],
        ]}
      />
      <Callout>
        The smoke decision runs with the model broker disabled. A graph that calls{" "}
        <Mono>ask_model()</Mono> still passes — the call returns a stub — because validation is about
        whether the code runs, not about whether a model happened to be reachable at that second.
      </Callout>

      <H2>Editing and versions</H2>
      <P>
        The code is yours to change. Edit it directly, or change the description and regenerate; both
        go through the same validation. Every save is a numbered version you can look at and restore,
        so a promising agent you then ruined is two clicks from being back.
      </P>
      <H3>Reading the graph</H3>
      <P>
        Next to the editor is the graph as LangGraph itself reports it — nodes and edges from{" "}
        <Mono>get_graph()</Mono>, not a picture we drew. If the rendering does not match what you
        described, the code does not either, and that is the fastest way to notice.
      </P>

      <H2>Then what</H2>
      <P>
        An authored agent runs in <DocLink to="sandbox">the sandbox</DocLink>: no network, a fresh
        process per decision, hard CPU and memory ceilings. From there it can{" "}
        <button onClick={ctx.onBacktest} style={{ color: "var(--amber)" }}>backtest</button> against
        any market and enter <DocLink to="duels">duels</DocLink> like any other.
      </P>
    </>
  );
}
