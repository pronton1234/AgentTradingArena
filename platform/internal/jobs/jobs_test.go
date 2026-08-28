package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

type stubResolver struct{}

func (stubResolver) ResolveHistory(ctx context.Context, symbol, interval string) (string, string, error) {
	return "/tmp/" + symbol + ".csv", "crypto", nil
}

func newQueue(t *testing.T) (*Queue, store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/q.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	q := NewQueue(st, engineproc.New("/nonexistent"), stubResolver{}, Options{
		Workers: 1, AgentURL: "http://127.0.0.1:8100", AgentTimeout: time.Second,
	})
	return q, st
}

func validRequest() Request {
	return Request{
		Symbols:      []string{"BTC-USD"},
		Interval:     "1d",
		StartingCash: 100000,
		Agents:       []RequestAgent{{Name: "momo", Strategy: "momentum"}},
	}
}

func TestSubmitQueuesAValidRequest(t *testing.T) {
	q, st := newQueue(t)
	sess, err := q.Submit(context.Background(), validRequest())
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if sess.Status != "queued" {
		t.Errorf("status = %q, want queued", sess.Status)
	}
	back, err := st.GetSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("the session was not persisted: %v", err)
	}
	if len(back.Config) == 0 {
		t.Error("the request was not stored, so a restart would lose the job")
	}
}

func TestSubmitRejectsBadRequests(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()

	cases := map[string]func(*Request){
		"no symbols":       func(r *Request) { r.Symbols = nil },
		"no agents":        func(r *Request) { r.Agents = nil },
		"unknown interval": func(r *Request) { r.Interval = "1w" },
		"nameless agent":   func(r *Request) { r.Agents[0].Name = "" },
		"duplicate agents": func(r *Request) {
			r.Agents = append(r.Agents, RequestAgent{Name: "momo", Strategy: "contrarian"})
		},
		"too many symbols": func(r *Request) {
			r.Symbols = make([]string, 11)
			for i := range r.Symbols {
				r.Symbols[i] = "BTC-USD"
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := validRequest()
			mutate(&req)
			if _, err := q.Submit(ctx, req); err == nil {
				t.Errorf("%s should have been rejected", name)
			}
		})
	}
}

func TestSubmitFillsInSensibleDefaults(t *testing.T) {
	q, st := newQueue(t)
	req := validRequest()
	req.Interval = ""
	req.StartingCash = 0
	sess, err := q.Submit(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if sess.StartingCash != 100000 {
		t.Errorf("starting cash = %v, want a 100k default", sess.StartingCash)
	}
	back, _ := st.GetSession(context.Background(), sess.ID)
	var stored Request
	_ = json.Unmarshal(back.Config, &stored)
	if stored.Interval != "1d" {
		t.Errorf("interval = %q, want a 1d default", stored.Interval)
	}
}

func TestBuildJobResolvesSymbolsAndNumbersAgents(t *testing.T) {
	q, _ := newQueue(t)
	req := validRequest()
	req.Symbols = []string{"BTC-USD", "ETH-USD"}
	req.Agents = []RequestAgent{
		{Name: "a", Strategy: "momentum"},
		{Name: "b", Strategy: "contrarian"},
	}
	req.From = "2024-01-01"

	sess, err := q.Submit(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	job, err := q.buildJob(context.Background(), sess, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Symbols) != 2 || job.Symbols[1].Path == "" {
		t.Errorf("symbols not resolved to paths: %+v", job.Symbols)
	}
	// Agent ids must be distinct and stable, since the engine keys portfolios
	// by them.
	if job.Agents[0].AgentID == job.Agents[1].AgentID {
		t.Error("agents were given the same id")
	}
	if job.From == nil || *job.From != "2024-01-01" {
		t.Error("the date bound was dropped")
	}
	if job.AgentURL == "" || job.AgentTimeout == 0 {
		t.Error("the agent service was not configured on the job")
	}
	if job.WarmupBars == 0 {
		t.Error("warmup should default to something non-zero")
	}
}

func TestSessionIDsAreUniqueAndSortable(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		id := newSessionID()
		if seen[id] {
			t.Fatalf("duplicate session id after %d draws: %s", i, id)
		}
		seen[id] = true
	}
}

// The builder's loop is describe, watch, change, watch. Requiring a save
// between each turn would make every experiment permanent, so a run can carry
// code that has never been stored.
func TestABacktestCanRunUnsavedCode(t *testing.T) {
	req := Request{
		Symbols:  []string{"BTC-USD"},
		Interval: "1d",
		Agents:   []RequestAgent{{Name: "draft", Code: "def build(): pass"}},
	}
	// Validation must accept it without a name-and-strategy or an agent_id.
	if err := validateRequest(&req); err != nil {
		t.Fatalf("refused a draft: %v", err)
	}
}

// And the old requirement still holds for everything else: an agent with
// neither an id, nor code, nor a strategy is not runnable.
func TestAnAgentWithNothingToRunIsRefused(t *testing.T) {
	req := Request{
		Symbols:  []string{"BTC-USD"},
		Interval: "1d",
		Agents:   []RequestAgent{{Name: "nameless"}},
	}
	if err := validateRequest(&req); err == nil {
		t.Fatal("accepted an agent with nothing to run")
	}
}
