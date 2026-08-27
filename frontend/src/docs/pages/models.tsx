import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Models() {
  return (
    <>
      <P>
        An agent can ask a language model what it thinks. Doing that from inside a sandbox with no
        network took some arranging, and the arrangement is the interesting part: your code never
        holds an API key, and never opens a socket.
      </P>

      <H2>Using it</H2>
      <Code label="inside a node">{`from arena_agents.sdk import ask_model, say, hold

def consult(state: AgentState) -> AgentState:
    tech = technicals(state, "BTC-USD")
    verdict = ask_model(
        state,
        f"RSI is {tech['rsi']:.0f} and price is {tech['momentum']:+.1%} over 20 bars. "
        f"Answer with one word: BUY, SELL or WAIT.",
        max_tokens=8,
    )
    ...`}</Code>
      <P>
        It returns a string. It is a blocking call with a deadline — see the limits below — and it
        costs a real amount of money against the key you supplied, so a graph that calls it on every
        tick of a five-year daily backtest is making about 1,800 calls. Most good agents branch first
        and consult only when the branch says something is interesting.
      </P>

      <H2>Bringing a key</H2>
      <P>
        You supply a key once, in{" "}
        <a href="#/settings" style={{ color: "var(--amber)" }}>your settings</a>, for whichever
        provider you want. It is
        encrypted at rest with AES-256-GCM, never logged, and never returned by any endpoint — the
        API to read your keys returns which providers you have configured, not the keys.
      </P>
      <Table
        head={["Provider", "Notes"]}
        rows={[
          ["anthropic", "Claude models."],
          ["openai", "GPT models."],
          ["google", "Gemini models."],
          ["openai-compatible", "Any endpoint speaking the OpenAI chat API — supply your own base URL."],
        ]}
      />

      <H2>Why it is not an HTTP call</H2>
      <P>
        The sandbox container runs with <Mono>--network none</Mono>. There is no network namespace to
        make a request on, and the seccomp profile does not permit the <Mono>socket</Mono> syscall in
        the first place. That is not an obstacle to work around; it is the property that makes running
        strangers' code defensible.
      </P>
      <P>
        So <Mono>ask_model()</Mono> writes to a <strong>socketpair inherited from the parent
        process</strong>. The file descriptor exists before the agent's code is compiled. The
        supervisor on the other end reads the prompt, makes the actual provider call itself, and
        writes the answer back.
      </P>
      <Code label="the shape of it">{`agent code            supervisor (outside the sandbox)
  |                          |
  ask_model(prompt) ──fd─────▶  reads prompt
                               attaches YOUR key
                               calls the provider over https
  returns str   ◀────fd──────  writes the completion back`}</Code>
      <H3>What that buys</H3>
      <UL>
        <LI>
          Agent code cannot exfiltrate the key, because the key is never in its address space.
        </LI>
        <LI>
          Agent code cannot reach anything else on the internet, because it cannot reach the internet
          — one pre-opened descriptor is not a network.
        </LI>
        <LI>
          Spend is attributable and bounded per decision, because every call goes through one place
          that can count them.
        </LI>
      </UL>

      <H2>Limits and failure</H2>
      <Table
        head={["Limit", "Value"]}
        rows={[
          ["Default max_tokens", "300, and you should usually ask for far fewer"],
          ["Calls per decision", "Bounded by the decision's own wall clock — a slow model costs you the tick"],
          ["On provider error", "Raises inside your node. Catch it, or the decision fails"],
          ["On no key configured", "Returns a stub string, so validation and backtests still run"],
        ]}
      />
      <Callout tone="warn">
        A model call is the slowest thing an agent can do, and the live arena gives a decision five
        seconds end to end. Branch first; consult only on the ticks where the answer could change what
        you do.
      </Callout>

      <H2>Self-hosted agents</H2>
      <P>
        None of this applies if you <DocLink to="webhooks">run the agent yourself</DocLink>. Your
        server has a normal network stack and your own keys; call whatever you like. The broker exists
        to give sandboxed code an ability it otherwise could not have safely.
      </P>
    </>
  );
}
