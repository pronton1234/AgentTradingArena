// Package engineproc runs the Rust backtest engine as a subprocess.
//
// One process per job. That buys three things worth more than the process
// overhead: a job that crashes takes down one backtest rather than the service,
// jobs cannot corrupt each other's state because they share none, and
// parallelism is the operating system's problem rather than a goroutine pool's.
//
// The engine streams newline-delimited JSON on stdout — progress events as it
// replays, then one result object. Logs go to stderr, so stdout stays a clean
// machine-readable stream.
package engineproc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Line is one NDJSON message from the engine.
type Line struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Progress mirrors the engine's progress enum. Only the fields the platform
// acts on are decoded.
type Progress struct {
	Event     string  `json:"event"`
	SessionID string  `json:"session_id"`
	Bars      int     `json:"bars"`
	Tick      uint64  `json:"tick"`
	Ts        int64   `json:"ts"`
	Fraction  float64 `json:"fraction"`
	AgentID   uint32  `json:"agent_id"`
	AgentName string  `json:"agent_name"`
	Reason    string  `json:"reason"`
	ElapsedMs float64 `json:"elapsed_ms"`
}

type Runner struct {
	// Path to the arena-engine binary.
	EnginePath string
	// How many stderr lines to keep for the error message when a run fails.
	StderrTail int
}

func New(enginePath string) *Runner {
	return &Runner{EnginePath: enginePath, StderrTail: 20}
}

// Available reports whether the engine binary exists and is executable, so the
// server can say so at startup rather than at the first job.
func (r *Runner) Available() error {
	info, err := os.Stat(r.EnginePath)
	if err != nil {
		return fmt.Errorf("engine binary not found at %s (build it with `cargo build --release`): %w",
			r.EnginePath, err)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s is not executable", r.EnginePath)
	}
	return nil
}

// RunBacktest streams a backtest job to the engine and returns the raw result.
//
// `onProgress` is called for each progress event; it must not block for long,
// since it runs on the pipe-reading path.
func (r *Runner) RunBacktest(
	ctx context.Context,
	job any,
	onProgress func(Progress),
) (json.RawMessage, error) {
	return r.run(ctx, "backtest", job, onProgress)
}

// RunDuel streams a duel job and returns the raw result.
//
// The same transport as a backtest, down to the 64MB scanner buffer: a duel
// result carries two equity curves, every fill and every line of reasoning,
// because the browser replays it bar by bar.
func (r *Runner) RunDuel(
	ctx context.Context,
	job any,
	onProgress func(Progress),
) (json.RawMessage, error) {
	return r.run(ctx, "duel", job, onProgress)
}

func (r *Runner) run(
	ctx context.Context,
	subcommand string,
	job any,
	onProgress func(Progress),
) (json.RawMessage, error) {
	payload, err := json.Marshal(job)
	if err != nil {
		return nil, fmt.Errorf("encoding job: %w", err)
	}

	// `--config -` reads the job from stdin, so a job never has to be written to
	// a temporary file that could outlive the process or leak its contents.
	cmd := exec.CommandContext(ctx, r.EnginePath, subcommand, "--config", "-")
	cmd.Stdin = strings.NewReader(string(payload))

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting engine: %w", err)
	}

	// Drain stderr concurrently. Not draining it would deadlock the engine as
	// soon as the pipe buffer filled with log lines.
	var wg sync.WaitGroup
	var errTail []string
	var errMu sync.Mutex
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			errMu.Lock()
			errTail = append(errTail, sc.Text())
			if len(errTail) > r.StderrTail {
				errTail = errTail[len(errTail)-r.StderrTail:]
			}
			errMu.Unlock()
		}
	}()

	var result json.RawMessage
	sc := bufio.NewScanner(stdout)
	// A result line carries the whole backtest — equity curves, every fill,
	// every reasoning event. The default 64KB scanner buffer is nowhere near
	// enough, and the failure mode is a truncated line that fails to parse.
	sc.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)

	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var line Line
		if err := json.Unmarshal(raw, &line); err != nil {
			// Not fatal: a stray line should not lose a completed backtest.
			continue
		}
		switch line.Type {
		case "progress":
			if onProgress != nil {
				var p Progress
				if err := json.Unmarshal(line.Data, &p); err == nil {
					onProgress(p)
				}
			}
		case "result":
			// Copy: the scanner reuses its buffer on the next Scan.
			result = append(json.RawMessage(nil), line.Data...)
		}
	}
	scanErr := sc.Err()

	waitErr := cmd.Wait()
	wg.Wait()

	errMu.Lock()
	tail := strings.Join(errTail, "\n")
	errMu.Unlock()

	if waitErr != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("backtest cancelled: %w", ctx.Err())
		}
		return nil, fmt.Errorf("engine exited with %v\n%s", waitErr, tail)
	}
	if scanErr != nil && scanErr != io.EOF {
		return nil, fmt.Errorf("reading engine output: %w", scanErr)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("engine produced no result\n%s", tail)
	}
	return result, nil
}
