package store

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func authoredAgent(t *testing.T, s *SQLite, name string) int64 {
	t.Helper()
	a := &model.Agent{Name: name, Kind: model.KindAuthored, Strategy: "custom", Status: model.StatusActive}
	if err := s.CreateAgent(context.Background(), a); err != nil {
		t.Fatalf("creating agent: %v", err)
	}
	return a.ID
}

func TestVersionsAreNumberedFromOne(t *testing.T) {
	s := newStore(t)
	id := authoredAgent(t, s, "first")
	ctx := context.Background()

	v := &model.AgentVersion{AgentID: id, Code: "def build(): pass"}
	if err := s.SaveAgentVersion(ctx, v); err != nil {
		t.Fatalf("save: %v", err)
	}
	if v.Version != 1 {
		t.Fatalf("first version = %d, want 1", v.Version)
	}
	if !v.IsCurrent {
		t.Fatal("a freshly saved version should be the current one")
	}
}

func TestSavingMakesTheNewestVersionCurrentAndOnlyIt(t *testing.T) {
	s := newStore(t)
	id := authoredAgent(t, s, "moving")
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: id, Code: "v"}); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	all, err := s.ListAgentVersions(ctx, id)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d versions, want 3", len(all))
	}
	if all[0].Version != 3 {
		t.Fatalf("newest first: got version %d", all[0].Version)
	}
	current := 0
	for _, v := range all {
		if v.IsCurrent {
			current++
		}
	}
	if current != 1 {
		t.Fatalf("%d versions marked current, want exactly 1", current)
	}
	cur, err := s.CurrentAgentVersion(ctx, id)
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if cur.Version != 3 {
		t.Fatalf("current is version %d, want 3", cur.Version)
	}
}

func TestRestoringCopiesForwardRatherThanMovingThePointer(t *testing.T) {
	// History stays append-only so "what was running then" keeps one answer,
	// and a rollback can itself be rolled back.
	s := newStore(t)
	id := authoredAgent(t, s, "rollback")
	ctx := context.Background()

	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: id, Code: "good"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: id, Code: "broken"}); err != nil {
		t.Fatal(err)
	}

	restored, err := s.RestoreAgentVersion(ctx, id, 1)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Version != 3 {
		t.Fatalf("restore produced version %d, want a new version 3", restored.Version)
	}
	if restored.Code != "good" {
		t.Fatalf("restored code = %q", restored.Code)
	}

	cur, _ := s.CurrentAgentVersion(ctx, id)
	if cur.Code != "good" {
		t.Fatalf("current code after restore = %q", cur.Code)
	}

	// The bad revision is still on the record.
	two, err := s.GetAgentVersion(ctx, id, 2)
	if err != nil {
		t.Fatalf("version 2 should still exist: %v", err)
	}
	if two.Code != "broken" {
		t.Fatalf("version 2 code = %q", two.Code)
	}
}

func TestVersionsAreScopedToTheirAgent(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	a := authoredAgent(t, s, "mine")
	b := authoredAgent(t, s, "yours")

	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: a, Code: "a1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: b, Code: "b1"}); err != nil {
		t.Fatal(err)
	}

	// Both start at 1 — numbering is per agent, not global.
	av, _ := s.CurrentAgentVersion(ctx, a)
	bv, _ := s.CurrentAgentVersion(ctx, b)
	if av.Version != 1 || bv.Version != 1 {
		t.Fatalf("per-agent numbering broken: %d and %d", av.Version, bv.Version)
	}
	if av.Code != "a1" || bv.Code != "b1" {
		t.Fatal("one agent's code leaked into another's history")
	}
	if _, err := s.GetAgentVersion(ctx, a, 2); err != ErrNoVersion {
		t.Fatalf("reading a neighbour's version returned %v, want ErrNoVersion", err)
	}
}

func TestTheGraphAndSummaryRoundTrip(t *testing.T) {
	// The version list draws the graph without re-running anything, so it has
	// to survive storage intact.
	s := newStore(t)
	id := authoredAgent(t, s, "shaped")
	ctx := context.Background()

	graph := json.RawMessage(`{"nodes":["a","b"],"edges":[{"source":"a","target":"b"}]}`)
	v := &model.AgentVersion{
		AgentID: id, Code: "x", Summary: "A breakout agent.",
		Description: "buy breakouts", Graph: graph,
	}
	if err := s.SaveAgentVersion(ctx, v); err != nil {
		t.Fatal(err)
	}
	got, err := s.CurrentAgentVersion(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Graph) != string(graph) {
		t.Fatalf("graph = %s", got.Graph)
	}
	if got.Summary != "A breakout agent." || got.Description != "buy breakouts" {
		t.Fatalf("summary/description lost: %q / %q", got.Summary, got.Description)
	}

	// The listing omits code but keeps everything needed to draw the history.
	list, _ := s.ListAgentVersions(ctx, id)
	if list[0].Code != "" {
		t.Fatal("the listing should not carry code")
	}
	if string(list[0].Graph) != string(graph) {
		t.Fatal("the listing should carry the graph")
	}
}

func TestAVersionNeedsAnAgentAndSomeCode(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	id := authoredAgent(t, s, "picky")

	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{Code: "x"}); err == nil {
		t.Fatal("saved a version with no agent")
	}
	if err := s.SaveAgentVersion(ctx, &model.AgentVersion{AgentID: id}); err == nil {
		t.Fatal("saved a version with no code")
	}
}

func TestAskingForAMissingVersionIsNotAnInternalError(t *testing.T) {
	s := newStore(t)
	id := authoredAgent(t, s, "empty")
	ctx := context.Background()

	if _, err := s.CurrentAgentVersion(ctx, id); err != ErrNoVersion {
		t.Fatalf("current on an agent with no versions = %v", err)
	}
	if _, err := s.RestoreAgentVersion(ctx, id, 7); err != ErrNoVersion {
		t.Fatalf("restoring a version that never existed = %v", err)
	}
}
