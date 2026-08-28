package duel

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/elo"
	"github.com/pronton1234/agent-trading-arena/platform/internal/engineproc"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// fakeStore is enough of storage to fight a duel.
type fakeStore struct {
	mu       sync.Mutex
	agents   map[int64]*model.Agent
	versions map[int64]*model.AgentVersion
	ratings  map[string]elo.Rating
	duels    map[string]*model.Duel
	finished map[string]model.DuelOutcome
	failed   map[string]string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		agents:   map[int64]*model.Agent{},
		versions: map[int64]*model.AgentVersion{},
		ratings:  map[string]elo.Rating{},
		duels:    map[string]*model.Duel{},
		finished: map[string]model.DuelOutcome{},
		failed:   map[string]string{},
	}
}

func key(id int64, m elo.Market) string { return string(m) + ":" + string(rune(id)) }

func (f *fakeStore) GetAgent(_ context.Context, id int64) (*model.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.agents[id], nil
}

func (f *fakeStore) CurrentAgentVersion(_ context.Context, id int64) (*model.AgentVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.versions[id]
	if v == nil {
		return nil, os.ErrNotExist
	}
	return v, nil
}

func (f *fakeStore) Rating(_ context.Context, id int64, m elo.Market) (elo.Rating, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.ratings[key(id, m)]; ok {
		return r, nil
	}
	return elo.Rating{AgentID: id, Market: m, Rating: elo.Default}, nil
}

func (f *fakeStore) PutRating(_ context.Context, r elo.Rating) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ratings[key(r.AgentID, r.Market)] = r
	return nil
}

func (f *fakeStore) RatedOpponents(_ context.Context, m elo.Market, exclude int64, rating float64) ([]model.LadderEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []model.LadderEntry{}
	for id, a := range f.agents {
		if id == exclude {
			continue
		}
		r, ok := f.ratings[key(id, m)]
		if !ok {
			r = elo.Rating{Rating: elo.Default}
		}
		if !elo.Fair(rating, r.Rating) {
			continue
		}
		out = append(out, model.LadderEntry{AgentID: id, AgentName: a.Name, Rating: r.Rating})
	}
	// The real query is ORDER BY abs(rating - ?), and AutoPair takes the first
	// row. A fake that returned map order would let a broken ordering pass.
	sort.Slice(out, func(i, j int) bool {
		return math.Abs(out[i].Rating-rating) < math.Abs(out[j].Rating-rating)
	})
	return out, nil
}

func (f *fakeStore) CreateDuel(_ context.Context, d *model.Duel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.duels[d.ID] = d
	return nil
}

func (f *fakeStore) FinishDuel(_ context.Context, id string, o model.DuelOutcome, _ json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished[id] = o
	return nil
}

func (f *fakeStore) FailDuel(_ context.Context, id, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed[id] = reason
	return nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// stubEngine is a script pretending to be arena-engine: it prints one result
// line and exits, so the orchestration can be tested without the real engine.
func stubEngine(t *testing.T, outcome string, margin float64) *engineproc.Runner {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-engine")
	script := "#!/bin/sh\ncat > /dev/null\n" +
		`echo '{"type":"result","data":{"outcome":"` + outcome +
		`","margin":` + strings.TrimSpace(jsonFloat(margin)) +
		`,"from_ts":1600000000000000000,"to_ts":1620000000000000000,` +
		`"challenger":{"result":{"agent_id":1}},"opponent":{"result":{"agent_id":2}}}}'` + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return engineproc.New(path)
}

func jsonFloat(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

func service(t *testing.T, st *fakeStore, engine *engineproc.Runner) *Service {
	s := New(st, engine, quiet())
	s.DataDir = t.TempDir()
	s.AgentURL = "http://agents.invalid"
	s.SandboxURL = "http://sandbox.invalid"
	return s
}

func twoAgents(st *fakeStore) {
	st.agents[1] = &model.Agent{ID: 1, Name: "challenger", Kind: model.KindHosted,
		Strategy: "momentum", Status: model.StatusActive}
	st.agents[2] = &model.Agent{ID: 2, Name: "opponent", Kind: model.KindHosted,
		Strategy: "contrarian", Status: model.StatusActive}
}

// --- the basics ------------------------------------------------------------

func TestAWinMovesBothRatingsInOppositeDirections(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "challenger_wins", 0.12))

	result, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto, Interference: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Duel.Outcome != "challenger_wins" {
		t.Fatalf("outcome = %q", result.Duel.Outcome)
	}
	if len(result.Updates) != 2 {
		t.Fatalf("got %d rating updates", len(result.Updates))
	}
	if result.Updates[0].Delta <= 0 {
		t.Errorf("the winner gained %.1f", result.Updates[0].Delta)
	}
	if result.Updates[1].Delta >= 0 {
		t.Errorf("the loser gained %.1f", result.Updates[1].Delta)
	}

	winner, _ := st.Rating(context.Background(), 1, elo.Crypto)
	if winner.Wins != 1 || winner.Games != 1 {
		t.Fatalf("the win was not recorded: %+v", winner)
	}
}

func TestADrawMovesNeitherRatingWhenTheyAreEven(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "draw", 0))

	result, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range result.Updates {
		if u.Delta != 0 {
			t.Errorf("an even draw moved a rating by %.3f", u.Delta)
		}
	}
	r, _ := st.Rating(context.Background(), 1, elo.Crypto)
	if r.Draws != 1 {
		t.Fatalf("the draw was not recorded: %+v", r)
	}
}

func TestASeedIsRecordedSoADuelCanBeReproduced(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "challenger_wins", 0.1))

	result, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Duel.Seed == 0 {
		t.Fatal("no seed was recorded")
	}

	// And an explicit seed is honoured, which is what reproducing one needs.
	again, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto, Seed: result.Duel.Seed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.Duel.Seed != result.Duel.Seed {
		t.Fatalf("seed %d was replaced by %d", result.Duel.Seed, again.Duel.Seed)
	}
}

func TestSeedsDoNotRepeat(t *testing.T) {
	// Two duels started in the same millisecond must not fight over the same
	// window, and a challenger who could predict the window could pick an agent
	// tuned to it.
	seen := map[int64]bool{}
	for i := 0; i < 500; i++ {
		s := newSeed()
		if s < 0 {
			t.Fatalf("negative seed %d", s)
		}
		if seen[s] {
			t.Fatal("a seed repeated")
		}
		seen[s] = true
	}
}

// --- refusals --------------------------------------------------------------

func TestAnAgentCannotDuelItself(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "draw", 0))
	_, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 1, Market: elo.Crypto,
	})
	if err != ErrSameAgent {
		t.Fatalf("err = %v", err)
	}
}

func TestPredictionMarketsHaveNoLadder(t *testing.T) {
	// A duel needs a random historical window with a known outcome, and a
	// contract that resolved once has no such history.
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "draw", 0))
	for _, m := range []elo.Market{"event", "prediction", ""} {
		if _, err := s.Fight(context.Background(), Request{
			ChallengerID: 1, OpponentID: 2, Market: m,
		}); err != ErrUnknownMarket {
			t.Errorf("market %q gave err = %v", m, err)
		}
	}
}

func TestAnUnknownAgentIsRefused(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	s := service(t, st, stubEngine(t, "draw", 0))
	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 404, Market: elo.Crypto,
	}); err != ErrUnknownAgent {
		t.Fatalf("err = %v", err)
	}
}

func TestAWithdrawnAgentCannotBeChallenged(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[2].Status = model.StatusDisqualified
	s := service(t, st, stubEngine(t, "draw", 0))
	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	}); err == nil {
		t.Fatal("a disqualified agent accepted a duel")
	}
}

func TestAnAuthoredAgentWithNoSavedCodeCannotDuel(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{ID: 2, Name: "empty", Kind: model.KindAuthored,
		Strategy: "custom", Status: model.StatusActive}
	s := service(t, st, stubEngine(t, "draw", 0))

	_, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	})
	if err == nil || !strings.Contains(err.Error(), "no saved version") {
		t.Fatalf("err = %v", err)
	}
	// And the duel is marked failed rather than left running forever.
	if len(st.failed) != 1 {
		t.Fatal("the duel was not marked failed")
	}
}

func TestADeploymentWithNoSandboxCannotRunAuthoredAgents(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{ID: 2, Name: "authored", Kind: model.KindAuthored,
		Strategy: "custom", Status: model.StatusActive}
	st.versions[2] = &model.AgentVersion{AgentID: 2, Code: "def build(): pass", Version: 1}

	s := service(t, st, stubEngine(t, "draw", 0))
	s.SandboxURL = ""

	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	}); err == nil || !strings.Contains(err.Error(), "no sandbox") {
		t.Fatalf("err = %v", err)
	}
}

func TestAnEngineFailureIsRecordedNotSilentlyDropped(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	dir := t.TempDir()
	path := filepath.Join(dir, "broken-engine")
	os.WriteFile(path, []byte("#!/bin/sh\nexit 3\n"), 0o755)

	s := service(t, st, engineproc.New(path))
	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	}); err == nil {
		t.Fatal("a broken engine reported success")
	}
	if len(st.failed) != 1 {
		t.Fatal("the failure was not recorded against the duel")
	}
}

func TestAnAgentCanOnlyBeInOneDuelAtATime(t *testing.T) {
	// Otherwise a bored user starts twenty and occupies every sandbox worker.
	st := newFakeStore()
	twoAgents(st)
	dir := t.TempDir()
	path := filepath.Join(dir, "slow-engine")
	os.WriteFile(path, []byte("#!/bin/sh\ncat > /dev/null\nsleep 1\n"+
		`echo '{"type":"result","data":{"outcome":"draw","margin":0}}'`+"\n"), 0o755)
	s := service(t, st, engineproc.New(path))

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Fight(context.Background(), Request{
				ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
			})
		}(i)
		time.Sleep(80 * time.Millisecond)
	}
	wg.Wait()

	refused := 0
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), "already in a duel") {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d of 2 concurrent duels were refused, want 1 (%v)", refused, errs)
	}
}

// --- matchmaking -----------------------------------------------------------

func TestAutoPairPicksTheNearestRating(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[3] = &model.Agent{ID: 3, Name: "close", Status: model.StatusActive}
	st.ratings[key(1, elo.Crypto)] = elo.Rating{AgentID: 1, Rating: 1400}
	st.ratings[key(2, elo.Crypto)] = elo.Rating{AgentID: 2, Rating: 1200}
	st.ratings[key(3, elo.Crypto)] = elo.Rating{AgentID: 3, Rating: 1390}

	s := service(t, st, stubEngine(t, "draw", 0))
	got, err := s.AutoPair(context.Background(), 1, elo.Crypto)
	if err != nil {
		t.Fatal(err)
	}
	if got != 3 {
		t.Fatalf("paired with %d, want the nearest rating (3)", got)
	}
}

func TestAutoPairRefusesAMismatch(t *testing.T) {
	// Beyond 400 points the outcome is known in advance and both sides have
	// wasted a duel.
	st := newFakeStore()
	twoAgents(st)
	st.ratings[key(1, elo.Crypto)] = elo.Rating{AgentID: 1, Rating: 1900}
	st.ratings[key(2, elo.Crypto)] = elo.Rating{AgentID: 2, Rating: 1000}

	s := service(t, st, stubEngine(t, "draw", 0))
	if _, err := s.AutoPair(context.Background(), 1, elo.Crypto); err != ErrNoOpponent {
		t.Fatalf("err = %v", err)
	}
}

func TestTheJobSendsCodeForAnAuthoredAgentAndAnEndpointForBoth(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{ID: 2, Name: "authored", Kind: model.KindAuthored,
		Strategy: "custom", Status: model.StatusActive}
	st.versions[2] = &model.AgentVersion{AgentID: 2, Code: "def build(): pass", Version: 4}

	s := service(t, st, stubEngine(t, "draw", 0))
	job, err := s.buildJob(context.Background(),
		&model.Duel{ID: "d", Seed: 5, Interference: true},
		st.agents[1], st.agents[2], elo.Crypto)
	if err != nil {
		t.Fatal(err)
	}

	// The built-in side goes to the default agent service.
	if job.Challenger.Endpoint != "" {
		t.Errorf("a hosted agent was given an endpoint: %q", job.Challenger.Endpoint)
	}
	// The authored side goes to the sandbox, with its code alongside.
	if job.Opponent.Endpoint != "http://sandbox.invalid" {
		t.Errorf("authored endpoint = %q", job.Opponent.Endpoint)
	}
	if job.Opponent.Config["code"] != "def build(): pass" {
		t.Error("the agent's code was not sent")
	}
	// A duel must not spend anyone's model budget.
	if job.LLMEveryN != 0 {
		t.Errorf("llm_every_n = %d, want 0", job.LLMEveryN)
	}
	if job.WindowBars != WindowBars || job.WarmupBars != WarmupBars {
		t.Errorf("window %d/%d", job.WindowBars, job.WarmupBars)
	}
}

func TestEachMarketUsesItsOwnInstrument(t *testing.T) {
	st := newFakeStore()
	s := service(t, st, stubEngine(t, "draw", 0))

	crypto := s.symbolsFor(elo.Crypto, "", 1)
	equity := s.symbolsFor(elo.Equity, "", 1)
	if crypto[0].Class != "crypto" || !strings.Contains(crypto[0].Symbol, "BTC") {
		t.Errorf("crypto duels use %+v", crypto)
	}
	if equity[0].Class != "equity" {
		t.Errorf("equity duels use %+v", equity)
	}
	if crypto[0].Path == equity[0].Path {
		t.Error("both markets read the same data file")
	}
}

func TestAWebhookAgentIsRoutedThroughTheSigningProxy(t *testing.T) {
	// Straight at its own URL, the engine would post to {url}/decide with no
	// signature — which a correctly written webhook refuses, so the agent
	// would forfeit for doing exactly the right thing.
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{
		ID: 2, Name: "self-hosted", Kind: model.KindWebhook, Strategy: "custom",
		WebhookURL: "https://someone.example.com/agent", Status: model.StatusActive,
	}
	s := service(t, st, stubEngine(t, "draw", 0))
	s.SelfURL = "http://127.0.0.1:8080"

	job, err := s.buildJob(context.Background(),
		&model.Duel{ID: "d", Seed: 1}, st.agents[1], st.agents[2], elo.Crypto)
	if err != nil {
		t.Fatal(err)
	}
	if job.Opponent.Endpoint != "http://127.0.0.1:8080/internal/webhook/2" {
		t.Fatalf("endpoint = %q; the engine would call the webhook unsigned", job.Opponent.Endpoint)
	}
	if strings.Contains(job.Opponent.Endpoint, "someone.example.com") {
		t.Fatal("the agent's own URL was handed to the engine")
	}
}

func TestAWebhookAgentCannotDuelWithoutAReachablePlatform(t *testing.T) {
	// Better to refuse than to send requests the agent is right to reject.
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{
		ID: 2, Name: "self-hosted", Kind: model.KindWebhook,
		WebhookURL: "https://someone.example.com/agent", Status: model.StatusActive,
	}
	s := service(t, st, stubEngine(t, "draw", 0))
	s.SelfURL = ""

	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	}); err == nil {
		t.Fatal("a webhook duel was attempted with no way to reach the platform")
	}
}

func TestAWebhookAgentWithNoURLIsRefused(t *testing.T) {
	st := newFakeStore()
	twoAgents(st)
	st.agents[2] = &model.Agent{ID: 2, Name: "empty", Kind: model.KindWebhook,
		Status: model.StatusActive}
	s := service(t, st, stubEngine(t, "draw", 0))

	if _, err := s.Fight(context.Background(), Request{
		ChallengerID: 1, OpponentID: 2, Market: elo.Crypto,
	}); err == nil {
		t.Fatal("a webhook agent with no URL accepted a duel")
	}
}

// Both agents face the identical universe, drawn by the duel's own seed.
//
// That is what makes the draw fair: neither side is advantaged by it, the
// challenger cannot foresee it and enter an agent tuned to those names, and the
// same seed reproduces the same duel so a disputed result can be re-run rather
// than argued about.
func TestTheUniverseIsDrawnFromTheSeed(t *testing.T) {
	dir := t.TempDir()
	// Twelve cached names to draw from.
	for _, sym := range []string{
		"AAPL", "MSFT", "NVDA", "GOOGL", "META", "AVGO",
		"ORCL", "CRM", "AMD", "ADBE", "CSCO", "ACN",
	} {
		if err := os.WriteFile(filepath.Join(dir, sym+"-1d.csv"), []byte("Date\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	first := drawSymbols(dir, elo.Equity, "tech", 424242, 5)
	again := drawSymbols(dir, elo.Equity, "tech", 424242, 5)
	other := drawSymbols(dir, elo.Equity, "tech", 999999, 5)

	if len(first) != 5 {
		t.Fatalf("drew %d names, want 5: %v", len(first), first)
	}
	if !slices.Equal(first, again) {
		t.Fatalf("the same seed drew a different universe:\n  %v\n  %v", first, again)
	}
	if slices.Equal(first, other) {
		t.Fatalf("two different seeds drew the same universe: %v", first)
	}
}

// A name with no cached bars would be traded as if it had no price. A duel
// fought over a smaller universe than it claims is a duel reporting the wrong
// thing.
func TestOnlyCachedSymbolsAreDrawn(t *testing.T) {
	dir := t.TempDir()
	for _, sym := range []string{"AAPL", "MSFT", "NVDA"} {
		if err := os.WriteFile(filepath.Join(dir, sym+"-1d.csv"), []byte("Date\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	drawn := drawSymbols(dir, elo.Equity, "tech", 7, 25)
	if len(drawn) != 3 {
		t.Fatalf("drew %d from a cache of 3: %v", len(drawn), drawn)
	}
	for _, s := range drawn {
		if _, err := os.Stat(filepath.Join(dir, s+"-1d.csv")); err != nil {
			t.Errorf("drew %s, which has no bars", s)
		}
	}
}

// An empty cache must not produce an empty duel: falling back to one liquid
// name keeps duels working on a deployment nobody has warmed.
func TestAnUnwarmedCacheFallsBackRatherThanTradingNothing(t *testing.T) {
	st := newFakeStore()
	s := service(t, st, stubEngine(t, "draw", 0))
	s.DataDir = t.TempDir()

	symbols := s.symbolsFor(elo.Equity, "tech", 1)
	if len(symbols) == 0 {
		t.Fatal("a duel with nothing to trade")
	}
}

// A typo in an optional field should not refuse a duel.
func TestAnUnknownSectorFallsBackToTheWholeMarket(t *testing.T) {
	if got := SectorFor(elo.Equity, "definitely-not-a-sector"); got != "us-large-cap" {
		t.Errorf("unknown equity sector resolved to %q", got)
	}
	if got := SectorFor(elo.Crypto, ""); got != "crypto-majors" {
		t.Errorf("empty crypto sector resolved to %q", got)
	}
	if got := SectorFor(elo.Equity, "technology"); got != "tech" {
		t.Errorf("a synonym did not resolve: %q", got)
	}
}
