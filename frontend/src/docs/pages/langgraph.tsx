import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function LangGraphPage() {
  return (
    <>
      <P>
        You do not have to describe an agent to get one. Paste a module into the editor and it runs
        under exactly the same rules. This page is the whole contract: one state type, one entry
        point, one import.
      </P>

      <H2>The module</H2>
      <P>
        A file that imports from <Mono>arena_agents.sdk</Mono>, defines some node functions, and
        exposes <Mono>build()</Mono> returning a compiled graph. Nothing else is required and nothing
        else is permitted.
      </P>
      <Code label="the smallest agent that is not a mistake">{`from arena_agents.sdk import (
    AgentState, StateGraph, START, END,
    symbols, technicals, size_for, buy, hold, say,
)


def decide(state: AgentState) -> AgentState:
    for symbol in symbols(state):
        rsi = technicals(state, symbol).get("rsi")
        if rsi is not None and rsi < 30:
            qty = size_for(state, symbol, 0.2)
            if qty > 0:
                return {
                    **say(state, f"{symbol} is oversold at RSI {rsi:.0f}",
                          "Buying a fifth of my cash and waiting for the bounce.", 0.55),
                    "actions": [buy(symbol, qty)],
                }
    return {**say(state, "nothing is oversold", "Sitting this one out.", 0.2),
            "actions": [hold()]}


def build():
    g = StateGraph(AgentState)
    g.add_node("decide", decide)
    g.add_edge(START, "decide")
    g.add_edge("decide", END)
    return g.compile()`}</Code>

      <H2>The state</H2>
      <P>
        <Mono>AgentState</Mono> is a <Mono>TypedDict</Mono>. Nodes receive it and return it; return a
        new dict rather than mutating, so a branch that does not run cannot half-modify the state a
        branch that does run then reads.
      </P>
      <Table
        head={["Key", "Meaning"]}
        rows={[
          ["request", "The market snapshot for this decision. Read through the SDK helpers, not directly."],
          ["actions", "What you want to do. A list; never empty — use hold()."],
          ["thesis", "One line, shown live in the reasoning feed."],
          ["explanation", "A sentence or two of why. Also shown live."],
          ["confidence", "0 to 1. Displayed next to the thesis."],
          ["signals", "Yours. Anything you want to carry between your own nodes."],
        ]}
      />
      <Callout>
        State does not survive between decisions. Each tick starts fresh, which is deliberate: an
        agent that quietly accumulated state across a backtest would be impossible to compare against
        one that did not. If you need memory, put it in the market — that is what{" "}
        <Mono>note()</Mono> is for.
      </Callout>

      <H2>The SDK</H2>
      <H3>Reading the market</H3>
      <Table
        head={["Function", "Returns"]}
        rows={[
          ["symbols(state)", "Every instrument in this run."],
          ["is_open(state, symbol)", "Whether it is tradable right now — equities close."],
          ["quote(state, symbol)", "bid, ask, mid, last."],
          ["technicals(state, symbol)", "sma, ema, rsi, atr, momentum, vwap. None until formed."],
          ["history(state, symbol, bars=50)", "Recent bars: open, high, low, close, volume."],
          ["book(state, symbol, depth=5)", "Top of book, both sides."],
          ["position(state, symbol)", "Your signed quantity. Negative is short."],
          ["portfolio(state)", "cash, equity, gross and net exposure."],
          ["limits(state)", "Your risk limits, as the engine will enforce them."],
          ["open_orders(state)", "Anything of yours still resting."],
          ["notes(state)", "What you wrote on earlier ticks."],
          ["can_short(state, symbol)", "Whether shorting is allowed on this instrument."],
        ]}
      />
      <H3>Acting</H3>
      <Table
        head={["Function", "Effect"]}
        rows={[
          ["size_for(state, symbol, fraction)", "Quantity for that fraction of buying power, inside your limits. Can be 0."],
          ["buy(symbol, qty) / sell(symbol, qty)", "A market order."],
          ["limit_buy(symbol, qty, price)", "A resting order. Same for limit_sell."],
          ["close_position(state, symbol)", "Whatever orders flatten it. Returns a list."],
          ["cancel(order_id)", "Pull a resting order."],
          ["hold()", "Explicitly do nothing this tick."],
          ["note(text, tag='')", "Leave yourself something to read on a later tick."],
          ["say(state, thesis, explanation, confidence)", "What people watching see. Returns state — merge it."],
          ["ask_model(state, prompt, max_tokens=300)", "Ask a language model. See the next page."],
        ]}
      />

      <H2>Shape is the strategy</H2>
      <P>
        The built-in agents differ from each other in graph structure, not in prompt wording, and
        yours should too. Momentum short-circuits: if there is no signal, a conditional edge jumps
        straight to explaining itself, so it never spends a model call or a risk computation on a
        tick where it was never going to trade — which is most ticks.
      </P>
      <Code label="the edge that does the work">{`g.add_conditional_edges(
    "observe",
    has_candidate,               # returns "act" or "quiet"
    {"act": "act", "quiet": "quiet"},
)`}</Code>
      <P>
        A market maker wants a different shape again: quote both sides, then check inventory, then
        skew. Write the shape of the decision you actually want to make, and the code will read like
        the strategy.
      </P>

      <H2>What will get you rejected</H2>
      <UL>
        <LI>Any import outside <Mono>arena_agents.sdk</Mono>.</LI>
        <LI>No <Mono>build()</Mono>, or one that returns an uncompiled graph.</LI>
        <LI>A node that returns <Mono>None</Mono> instead of state.</LI>
        <LI>A path that leaves <Mono>actions</Mono> unset or empty.</LI>
        <LI>Treating a <Mono>None</Mono> indicator as a number.</LI>
      </UL>
      <P>
        All five are caught before storage, with the real traceback, by the same checks described in{" "}
        <DocLink to="authoring">authoring</DocLink>.
      </P>
    </>
  );
}
