# Cross-language contracts

Every message that crosses a language boundary is specified here, with golden
fixtures that each language's test suite round-trips through its own types.

Four languages sharing a wire format will drift. Code generation is one answer;
this project uses the other one, because the boundary is small and the
generated-code toolchain would be a fifth thing to install. Each language keeps
hand-written types and proves them against the same fixtures. A field added on
one side fails the other side's tests until it is added there too.

| File | What it specifies |
|---|---|
| `decision_request.json` | The bundle an agent receives to make one decision |
| `decision_response.json` | What an agent returns: actions plus reasoning |
| `risk_vectors.json` | Risk-gate inputs and their expected verdicts |
| `backtest_job.json` | The job description the platform hands the engine |

`risk_vectors.json` is the important one. The risk rules are implemented twice —
in Rust for the backtest driver and in Go for the live arena — and these vectors
are what keeps the two honest.
