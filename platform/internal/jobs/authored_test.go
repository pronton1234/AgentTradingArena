package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// The one thing this site is for: testing the agent you just built. It was
// impossible — a backtest carried only a strategy name, so it could run the
// four built-ins and nothing else.

func queueWith(t *testing.T, sandbox string) (*Queue, *fakeStore) {
	t.Helper()
	st := newFakeJobStore()
	q := &Queue{store: st, sandboxURL: sandbox, agentURL: "http://agents.invalid"}
	return q, st
}

func TestABuiltInStrategyGoesToTheAgentService(t *testing.T) {
	q, _ := queueWith(t, "http://sandbox.invalid")
	spec, err := q.agentSpec(context.Background(), 1, RequestAgent{
		Name: "momentum", Strategy: "momentum",
	})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Endpoint != "" {
		t.Fatalf("a built-in was given its own endpoint: %q", spec.Endpoint)
	}
	if spec.Strategy != "momentum" {
		t.Fatalf("strategy = %q", spec.Strategy)
	}
}

func TestAnAuthoredAgentGoesToTheSandboxWithItsCode(t *testing.T) {
	q, st := queueWith(t, "http://sandbox.invalid")
	st.agents[7] = &model.Agent{ID: 7, Name: "my-agent", Kind: model.KindAuthored, Strategy: "custom"}
	st.versions[7] = &model.AgentVersion{AgentID: 7, Version: 3, Code: "def build(): pass"}

	spec, err := q.agentSpec(context.Background(), 1, RequestAgent{AgentID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Endpoint != "http://sandbox.invalid" {
		t.Fatalf("endpoint = %q", spec.Endpoint)
	}
	if spec.Name != "my-agent" {
		t.Fatalf("name = %q; it should come from storage, not the request", spec.Name)
	}

	var config map[string]any
	if err := json.Unmarshal(spec.Config, &config); err != nil {
		t.Fatal(err)
	}
	if config["code"] != "def build(): pass" {
		t.Fatal("the agent's code was not sent")
	}
	if config["version"] != float64(3) {
		t.Fatalf("version = %v", config["version"])
	}
}

func TestTheRequestCannotOverrideWhoAnAgentIs(t *testing.T) {
	// Otherwise somebody could name their own agent id and somebody else's
	// strategy, or claim a name they do not own.
	q, st := queueWith(t, "http://sandbox.invalid")
	st.agents[7] = &model.Agent{ID: 7, Name: "real-name", Kind: model.KindAuthored, Strategy: "custom"}
	st.versions[7] = &model.AgentVersion{AgentID: 7, Version: 1, Code: "x"}

	spec, err := q.agentSpec(context.Background(), 1, RequestAgent{
		AgentID: 7, Name: "something-else", Strategy: "momentum",
	})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Name != "real-name" || spec.Strategy != "custom" {
		t.Fatalf("the request overrode storage: %+v", spec)
	}
}

func TestAnAuthoredAgentWithNoSavedVersionIsRefusedClearly(t *testing.T) {
	q, st := queueWith(t, "http://sandbox.invalid")
	st.agents[7] = &model.Agent{ID: 7, Name: "empty", Kind: model.KindAuthored}

	_, err := q.agentSpec(context.Background(), 1, RequestAgent{AgentID: 7})
	if err == nil || !strings.Contains(err.Error(), "no saved version") {
		t.Fatalf("err = %v", err)
	}
}

func TestWithoutASandboxAuthoredAgentsAreRefusedRatherThanRunAnyway(t *testing.T) {
	// Running a stranger's Python in the platform's own process would be the
	// worst possible way to make this feature work.
	q, st := queueWith(t, "")
	st.agents[7] = &model.Agent{ID: 7, Name: "mine", Kind: model.KindAuthored}
	st.versions[7] = &model.AgentVersion{AgentID: 7, Version: 1, Code: "x"}

	_, err := q.agentSpec(context.Background(), 1, RequestAgent{AgentID: 7})
	if err == nil || !strings.Contains(err.Error(), "nowhere safe") {
		t.Fatalf("err = %v", err)
	}
}

func TestAWebhookIsRefusedWithSomewhereElseToGo(t *testing.T) {
	// It cannot be called by the engine directly — the platform signs those —
	// and 250 signed round-trips to somebody's laptop is a different kind of
	// slow. The error says where webhooks do compete.
	q, st := queueWith(t, "http://sandbox.invalid")
	st.agents[9] = &model.Agent{
		ID: 9, Name: "self-hosted", Kind: model.KindWebhook,
		WebhookURL: "https://example.com/decide",
	}

	_, err := q.agentSpec(context.Background(), 1, RequestAgent{AgentID: 9})
	if err == nil {
		t.Fatal("a webhook was accepted into a backtest")
	}
	if !strings.Contains(err.Error(), "duels") {
		t.Fatalf("the error does not say where it can compete: %v", err)
	}
}

func TestAnAgentWithNeitherStrategyNorIdIsRefused(t *testing.T) {
	q, _ := queueWith(t, "")
	if _, err := q.agentSpec(context.Background(), 1, RequestAgent{Name: "nameless"}); err == nil {
		t.Fatal("an agent with nothing to run was accepted")
	}
}

func TestAnUnknownAgentIdIsRefused(t *testing.T) {
	q, _ := queueWith(t, "http://sandbox.invalid")
	if _, err := q.agentSpec(context.Background(), 1, RequestAgent{AgentID: 4040}); err == nil {
		t.Fatal("an agent that does not exist was accepted")
	}
}

// --- a store that holds just enough --------------------------------------

type fakeStore struct {
	agents   map[int64]*model.Agent
	versions map[int64]*model.AgentVersion
	store.Store
}

func newFakeJobStore() *fakeStore {
	return &fakeStore{
		agents:   map[int64]*model.Agent{},
		versions: map[int64]*model.AgentVersion{},
	}
}

func (f *fakeStore) GetAgent(_ context.Context, id int64) (*model.Agent, error) {
	if a, ok := f.agents[id]; ok {
		return a, nil
	}
	return nil, errNotFound
}

func (f *fakeStore) CurrentAgentVersion(_ context.Context, id int64) (*model.AgentVersion, error) {
	if v, ok := f.versions[id]; ok {
		return v, nil
	}
	return nil, errNotFound
}

var errNotFound = errorString("not found")

type errorString string

func (e errorString) Error() string { return string(e) }
