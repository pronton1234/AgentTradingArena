package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func newStore(t *testing.T) *SQLite {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAgentRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	a := &model.Agent{
		Name:         "momentum-opus",
		Kind:         model.KindHosted,
		Strategy:     "momentum",
		Config:       json.RawMessage(`{"model":"claude-opus-5"}`),
		OwnerKeyHash: "hash123",
		OwnerLabel:   "reference",
	}
	if err := s.CreateAgent(ctx, a); err != nil {
		t.Fatalf("create: %v", err)
	}
	if a.ID == 0 {
		t.Fatal("id was not assigned")
	}

	got, err := s.GetAgent(ctx, a.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != "momentum-opus" || got.Strategy != "momentum" {
		t.Errorf("wrong agent back: %+v", got)
	}
	if string(got.Config) != `{"model":"claude-opus-5"}` {
		t.Errorf("config mangled: %s", got.Config)
	}
	if got.Status != model.StatusActive {
		t.Errorf("status should default to active, got %q", got.Status)
	}
}

func TestAgentLookupByKeyHashRefusesAnEmptyKey(t *testing.T) {
	// An empty hash must never match an agent. Without this, an unauthenticated
	// request would authenticate as whichever agent happened to have a blank
	// key column.
	ctx := context.Background()
	s := newStore(t)
	a := &model.Agent{Name: "x", Kind: model.KindHosted, Strategy: "momentum"}
	if err := s.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AgentByKeyHash(ctx, ""); err != ErrNotFound {
		t.Fatalf("empty key resolved to an agent: %v", err)
	}
}

func TestDuplicateAgentNameIsRejected(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a := &model.Agent{Name: "dupe", Kind: model.KindHosted, Strategy: "momentum"}
	if err := s.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := &model.Agent{Name: "dupe", Kind: model.KindHosted, Strategy: "contrarian"}
	if err := s.CreateAgent(ctx, b); err == nil {
		t.Fatal("a duplicate name should be refused")
	}
}

func TestMissingRowsReturnNotFound(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.GetAgent(ctx, 999); err != ErrNotFound {
		t.Errorf("agent: got %v, want ErrNotFound", err)
	}
	if _, err := s.GetSession(ctx, "nope"); err != ErrNotFound {
		t.Errorf("session: got %v, want ErrNotFound", err)
	}
}

func TestSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	sess := &model.Session{
		ID:           "sess-1",
		Kind:         model.SessionBacktest,
		Status:       model.SessionQueued,
		Symbols:      []string{"BTC-USD", "ETH-USD"},
		StartingCash: 100000,
		Config:       json.RawMessage(`{"interval":"1d"}`),
	}
	if err := s.CreateSession(ctx, sess); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := s.GetSession(ctx, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Symbols) != 2 || got.Symbols[0] != "BTC-USD" {
		t.Errorf("symbols mangled: %v", got.Symbols)
	}

	now := time.Now()
	got.Status = model.SessionDone
	got.EndedAt = &now
	got.Progress = 1.0
	got.Result = json.RawMessage(`{"bars":500}`)
	if err := s.UpdateSession(ctx, got); err != nil {
		t.Fatal(err)
	}

	back, _ := s.GetSession(ctx, "sess-1")
	if back.Status != model.SessionDone || back.Progress != 1.0 {
		t.Errorf("update did not stick: %+v", back)
	}
	if string(back.Result) != `{"bars":500}` {
		t.Errorf("result mangled: %s", back.Result)
	}
	// The config was not touched by the update, so it must survive.
	if string(back.Config) != `{"interval":"1d"}` {
		t.Errorf("config was clobbered by an unrelated update: %s", back.Config)
	}
}

func TestClaimingIsAtomicAcrossWorkers(t *testing.T) {
	// Two workers must never get the same job. This is the property the whole
	// queue rests on.
	ctx := context.Background()
	s := newStore(t)

	for _, id := range []string{"a", "b"} {
		if err := s.CreateSession(ctx, &model.Session{
			ID: id, Kind: model.SessionBacktest, Status: model.SessionQueued,
		}); err != nil {
			t.Fatal(err)
		}
		// Distinct creation times so ordering is deterministic.
		time.Sleep(2 * time.Millisecond)
	}

	first, err := s.ClaimQueuedSession(ctx, model.SessionBacktest)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	second, err := s.ClaimQueuedSession(ctx, model.SessionBacktest)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("the same session was claimed twice: %s", first.ID)
	}
	if first.ID != "a" {
		t.Errorf("the queue should be FIFO, got %s first", first.ID)
	}
	if _, err := s.ClaimQueuedSession(ctx, model.SessionBacktest); err != ErrNotFound {
		t.Errorf("an empty queue should report ErrNotFound, got %v", err)
	}
}

func TestClaimingIgnoresOtherKinds(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if err := s.CreateSession(ctx, &model.Session{
		ID: "live-1", Kind: model.SessionLive, Status: model.SessionQueued,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimQueuedSession(ctx, model.SessionBacktest); err != ErrNotFound {
		t.Error("a backtest worker claimed a live session")
	}
}

func TestFillsAndEquityAndReasoning(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	fills := []model.Fill{
		{SessionID: "s", AgentID: 1, TsNano: 100, Symbol: "BTC-USD", Side: "buy", Qty: 1, Price: 100, VsAgent: false},
		{SessionID: "s", AgentID: 1, TsNano: 200, Symbol: "BTC-USD", Side: "sell", Qty: 1, Price: 110, RealizedPnL: 10, VsAgent: true},
		{SessionID: "s", AgentID: 2, TsNano: 150, Symbol: "ETH-USD", Side: "buy", Qty: 5, Price: 20},
	}
	if err := s.AppendFills(ctx, fills); err != nil {
		t.Fatal(err)
	}

	all, err := s.ListFills(ctx, "s", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Errorf("got %d fills, want 3", len(all))
	}
	if !all[0].VsAgent {
		t.Error("the newest fill should be first and should be the agent-vs-agent one")
	}

	one, _ := s.ListFills(ctx, "s", 2, 100)
	if len(one) != 1 || one[0].Symbol != "ETH-USD" {
		t.Errorf("filtering by agent failed: %+v", one)
	}

	if err := s.AppendEquity(ctx, []model.EquityPoint{
		{SessionID: "s", AgentID: 1, TsNano: 100, Equity: 100000, Cash: 100000},
		{SessionID: "s", AgentID: 1, TsNano: 200, Equity: 101000, Cash: 90000, Drawdown: 0.0},
	}); err != nil {
		t.Fatal(err)
	}
	curve, _ := s.ListEquity(ctx, "s", 1)
	if len(curve) != 2 || curve[0].TsNano != 100 {
		t.Errorf("equity curve must come back oldest first: %+v", curve)
	}

	// Re-appending the same timestamp replaces rather than duplicating, so a
	// restarted arena does not double up its curve.
	if err := s.AppendEquity(ctx, []model.EquityPoint{
		{SessionID: "s", AgentID: 1, TsNano: 200, Equity: 999},
	}); err != nil {
		t.Fatal(err)
	}
	curve, _ = s.ListEquity(ctx, "s", 1)
	if len(curve) != 2 || curve[1].Equity != 999 {
		t.Errorf("re-appending a point should replace it: %+v", curve)
	}

	if err := s.AppendReasoning(ctx, []model.ReasoningEvent{{
		SessionID: "s", AgentID: 1, AgentName: "momo", TsNano: 100,
		Thesis: "trending", Signals: json.RawMessage(`{"momentum":0.05}`),
		Actions: []string{"buy 1 BTC-USD"}, Rejections: []string{"order too large"},
		UsedLLM: true, Model: "claude-opus-5",
	}}); err != nil {
		t.Fatal(err)
	}
	events, _ := s.ListReasoning(ctx, "s", 10)
	if len(events) != 1 {
		t.Fatalf("got %d reasoning events", len(events))
	}
	e := events[0]
	if e.Thesis != "trending" || !e.UsedLLM || e.Model != "claude-opus-5" {
		t.Errorf("reasoning mangled: %+v", e)
	}
	if len(e.Actions) != 1 || len(e.Rejections) != 1 {
		t.Errorf("actions/rejections lost: %+v", e)
	}
	if string(e.Signals) != `{"momentum":0.05}` {
		t.Errorf("signals mangled: %s", e.Signals)
	}
}

func TestNotesComeBackOldestFirst(t *testing.T) {
	// An agent reads its own notes as a narrative, so order matters.
	ctx := context.Background()
	s := newStore(t)
	for i, text := range []string{"first", "second", "third"} {
		if err := s.AppendNote(ctx, model.StrategyNote{
			SessionID: "s", AgentID: 1, TsNano: int64(i + 1), Note: text,
		}); err != nil {
			t.Fatal(err)
		}
	}
	notes, err := s.ListNotes(ctx, "s", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 3 || notes[0].Note != "first" || notes[2].Note != "third" {
		t.Errorf("wrong order: %+v", notes)
	}
}

func TestNotesLimitKeepsTheMostRecent(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for i := 0; i < 10; i++ {
		_ = s.AppendNote(ctx, model.StrategyNote{
			SessionID: "s", AgentID: 1, TsNano: int64(i), Note: string(rune('a' + i)),
		})
	}
	notes, _ := s.ListNotes(ctx, "s", 1, 3)
	if len(notes) != 3 || notes[2].Note != "j" {
		t.Errorf("the newest note should survive the limit: %+v", notes)
	}
}

func TestInstrumentUpsertIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	inst := model.Instrument{
		Symbol: "BTC-USD", Class: model.ClassCrypto, Settlement: model.SettlementContinuous,
		Venue: "COINBASE", TickSize: 0.01, Shortable: true, Source: "coinbase",
	}
	for i := 0; i < 3; i++ {
		if err := s.UpsertInstrument(ctx, inst); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := s.ListInstruments(ctx)
	if len(list) != 1 {
		t.Fatalf("upsert created %d rows", len(list))
	}

	inst.EventTitle = "changed"
	_ = s.UpsertInstrument(ctx, inst)
	list, _ = s.ListInstruments(ctx)
	if list[0].EventTitle != "changed" {
		t.Error("upsert did not update an existing row")
	}
}

func TestEventLogIsAppendOnlyAndPageable(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for i := 0; i < 5; i++ {
		if err := s.AppendEvent(ctx, "s", int64(i), "tick", json.RawMessage(`{"n":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.ListEvents(ctx, "s", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 {
		t.Fatalf("got %d events", len(first))
	}
	next, _ := s.ListEvents(ctx, "s", first[1].ID, 10)
	if len(next) != 3 {
		t.Errorf("paging from the last id should return the remaining 3, got %d", len(next))
	}
	if next[0].ID <= first[1].ID {
		t.Error("paging returned an event we already had")
	}
}

func TestEmptyBatchesAreNoOps(t *testing.T) {
	// The arena flushes on a timer and will often have nothing to write.
	ctx := context.Background()
	s := newStore(t)
	if err := s.AppendFills(ctx, nil); err != nil {
		t.Error(err)
	}
	if err := s.AppendEquity(ctx, nil); err != nil {
		t.Error(err)
	}
	if err := s.AppendReasoning(ctx, nil); err != nil {
		t.Error(err)
	}
}

func TestReasoningArraysComeBackAsArraysNeverNull(t *testing.T) {
	// A nil slice marshals to JSON `null`. The dashboard read `actions.length`
	// and white-screened the whole page on the first event that happened to
	// have no rejections. The API's contract is "always an array".
	ctx := context.Background()
	s := newStore(t)

	if err := s.AppendReasoning(ctx, []model.ReasoningEvent{{
		SessionID: "s", AgentID: 1, AgentName: "quiet", TsNano: 1,
		Thesis: "no signal",
		// Actions, Rejections and Signals all left nil on purpose.
	}}); err != nil {
		t.Fatal(err)
	}

	events, err := s.ListReasoning(ctx, "s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	e := events[0]
	if e.Actions == nil {
		t.Error("actions came back nil, which serializes to null")
	}
	if e.Rejections == nil {
		t.Error("rejections came back nil, which serializes to null")
	}

	encoded, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"actions":null`, `"rejections":null`, `"signals":null`} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("encoded event contains %s: %s", forbidden, encoded)
		}
	}
}

func TestAnExistingDatabaseGainsNewColumns(t *testing.T) {
	// CREATE TABLE IF NOT EXISTS does nothing to a table that already exists,
	// so a new column reaches fresh databases and silently misses every
	// existing one. This shipped broken: the platform refused to start with
	// "no such column: owner_user_id" against a database from the day before.
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")

	// A database created before the column existed.
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	agent := &model.Agent{Name: "before", Kind: model.KindHosted, Strategy: "momentum"}
	if err := first.CreateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if _, err := first.db.ExecContext(ctx, `ALTER TABLE agents DROP COLUMN owner_user_id`); err != nil {
		t.Skipf("this SQLite build cannot drop a column: %v", err)
	}
	first.Close()

	// Reopening must migrate it rather than fail.
	second, err := Open(path)
	if err != nil {
		t.Fatalf("reopening a database without the column failed: %v", err)
	}
	defer second.Close()

	got, err := second.GetAgent(ctx, agent.ID)
	if err != nil {
		t.Fatalf("reading an agent after migration: %v", err)
	}
	if got.Name != "before" {
		t.Errorf("the existing row did not survive: %+v", got)
	}
	if got.OwnerUserID != 0 {
		t.Errorf("the new column should default to 0, got %d", got.OwnerUserID)
	}
}

func TestAgentsAreListedForTheirOwner(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	mine := &model.Agent{Name: "mine", Kind: model.KindHosted, Strategy: "momentum", OwnerUserID: 7}
	theirs := &model.Agent{Name: "theirs", Kind: model.KindHosted, Strategy: "contrarian", OwnerUserID: 9}
	unowned := &model.Agent{Name: "unowned", Kind: model.KindWebhook, Strategy: "momentum"}
	for _, a := range []*model.Agent{mine, theirs, unowned} {
		if err := s.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	list, err := s.ListAgentsForUser(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "mine" {
		t.Errorf("one user saw another's agents: %+v", list)
	}
	// An unowned agent belongs to nobody's list, not everybody's.
	if got, _ := s.ListAgentsForUser(ctx, 0); len(got) != 0 {
		t.Errorf("user 0 saw %d agents", len(got))
	}
}
