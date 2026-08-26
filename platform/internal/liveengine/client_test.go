package liveengine

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

// enginePath locates the release binary, skipping if it has not been built.
func enginePath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "..", "engine", "target", "release", "arena-engine"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Skip("arena-engine not built; run `cargo build --release` in engine/")
	}
	return p
}

func newClient(t *testing.T) *Client {
	t.Helper()
	c := New(enginePath(t), slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestTheEngineSpeaksTheProtocol(t *testing.T) {
	c := newClient(t)
	if err := c.Ping(); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func TestCommandsBeforeInitAreRefusedRatherThanCrashing(t *testing.T) {
	c := newClient(t)
	if err := c.RegisterAgent(1, 1000); err == nil {
		t.Fatal("registering before init should be an error")
	}
	// And the process must still be usable afterwards: one bad command from the
	// orchestrator should not end a live session.
	if err := c.Ping(); err != nil {
		t.Fatalf("engine died after a rejected command: %v", err)
	}
}

func TestAMarketOrderTakesTheOfferNotTheMid(t *testing.T) {
	c := newClient(t)
	if err := c.Init([]InstrumentSpec{{Symbol: "BTC-USD", Class: "crypto"}}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := c.RegisterAgent(1, 100000); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateMarket("BTC-USD", 1_700_000_000_000_000_000, 94950, 95050, 95000, 1200, true); err != nil {
		t.Fatal(err)
	}

	res, err := c.Submit(1, "BTC-USD", "buy", 0.05, "market", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Fills) == 0 {
		t.Fatal("no fill")
	}
	if res.Fills[0].Price < 95050 {
		t.Errorf("filled at %v, which is better than the offer of 95050", res.Fills[0].Price)
	}
	if res.Fills[0].VsAgent {
		t.Error("a fill against seeded liquidity must not be reported as agent-vs-agent")
	}
}

func TestTwoAgentsCanTradeWithEachOther(t *testing.T) {
	// The premise of the arena: agents affect each other's fills, not just the
	// price feed's.
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{{Symbol: "BTC-USD", Class: "crypto"}}, nil, false)
	_ = c.RegisterAgent(1, 100000)
	_ = c.RegisterAgent(2, 100000)
	_ = c.UpdateMarket("BTC-USD", 1_700_000_000_000_000_000, 94950, 95050, 95000, 1200, true)

	price := 95000.0
	if _, err := c.Submit(2, "BTC-USD", "sell", 0.02, "limit", &price, "gtc"); err != nil {
		t.Fatal(err)
	}
	res, err := c.Submit(1, "BTC-USD", "buy", 0.02, "limit", &price, "gtc")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Fills) != 1 {
		t.Fatalf("expected one fill, got %d", len(res.Fills))
	}
	if !res.Fills[0].VsAgent {
		t.Error("crossing another agent's resting order must be flagged agent-vs-agent")
	}
	if res.Fills[0].Price != 95000 {
		t.Errorf("filled at %v; two real orders should meet at the agreed price", res.Fills[0].Price)
	}
}

func TestSnapshotReportsBooksPositionsAndTape(t *testing.T) {
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{
		{Symbol: "BTC-USD", Class: "crypto"},
		{Symbol: "AAPL", Class: "equity"},
	}, nil, false)
	_ = c.RegisterAgent(1, 100000)
	_ = c.UpdateMarket("BTC-USD", 1_700_000_000_000_000_000, 94950, 95050, 95000, 1200, true)
	// AAPL closed: the snapshot must say so, since agents gate on it.
	_ = c.UpdateMarket("AAPL", 1_700_000_000_000_000_000, 243.10, 243.14, 243.12, 0, false)
	_, _ = c.Submit(1, "BTC-USD", "buy", 0.05, "market", nil, "")

	snap, err := c.Snapshot(5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Instruments) != 2 {
		t.Fatalf("got %d instruments", len(snap.Instruments))
	}
	byName := map[string]InstrumentState{}
	for _, i := range snap.Instruments {
		byName[i.Symbol] = i
	}
	if !byName["BTC-USD"].IsOpen || byName["AAPL"].IsOpen {
		t.Error("market open/closed state did not survive the snapshot")
	}
	if byName["BTC-USD"].Book == nil || len(byName["BTC-USD"].Book.Asks) == 0 {
		t.Error("no seeded book on an open market")
	}
	// A closed market has no liquidity, which the book should reflect.
	if b := byName["AAPL"].Book; b != nil && len(b.Bids) > 0 {
		t.Error("a closed market should have no seeded depth")
	}

	if len(snap.Agents) != 1 || len(snap.Agents[0].Positions) != 1 {
		t.Fatalf("positions missing: %+v", snap.Agents)
	}
	if snap.Agents[0].Equity <= 0 {
		t.Error("equity was not computed")
	}
	if len(snap.Trades) == 0 || snap.TapeLen == 0 {
		t.Error("the tape is empty after a fill")
	}
}

func TestTheTapeCursorStreamsRatherThanResending(t *testing.T) {
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{{Symbol: "BTC-USD", Class: "crypto"}}, nil, false)
	_ = c.RegisterAgent(1, 1000000)
	_ = c.UpdateMarket("BTC-USD", 1, 94950, 95050, 95000, 100000, true)
	_, _ = c.Submit(1, "BTC-USD", "buy", 0.01, "market", nil, "")

	first, err := c.Snapshot(5, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := first.TapeLen
	if len(first.Trades) == 0 {
		t.Fatal("expected trades in the first snapshot")
	}

	again, err := c.Snapshot(5, seen)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Trades) != 0 {
		t.Errorf("the cursor returned %d already-seen trades", len(again.Trades))
	}

	_, _ = c.Submit(1, "BTC-USD", "buy", 0.01, "market", nil, "")
	third, _ := c.Snapshot(5, seen)
	if len(third.Trades) == 0 {
		t.Error("a new trade after the cursor was not returned")
	}
}

func TestHaltingAnAgentPullsItsQuotes(t *testing.T) {
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{{Symbol: "BTC-USD", Class: "crypto"}}, nil, false)
	_ = c.RegisterAgent(1, 100000)
	_ = c.UpdateMarket("BTC-USD", 1, 94950, 95050, 95000, 1200, true)

	price := 90000.0
	_, _ = c.Submit(1, "BTC-USD", "buy", 0.01, "limit", &price, "gtc")
	snap, _ := c.Snapshot(5, 0)
	if len(snap.Agents[0].OpenOrders) != 1 {
		t.Fatalf("expected a resting order, got %+v", snap.Agents[0].OpenOrders)
	}

	if err := c.Halt(1); err != nil {
		t.Fatal(err)
	}
	snap, _ = c.Snapshot(5, 0)
	if len(snap.Agents[0].OpenOrders) != 0 {
		t.Error("a halted agent still has resting orders, so it can still be filled")
	}
}

func TestBinarySettlementPaysHolders(t *testing.T) {
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{{Symbol: "KX-TEST", Class: "event", Expiry: 1}}, nil, false)
	_ = c.RegisterAgent(1, 10000)
	_ = c.UpdateMarket("KX-TEST", 1, 0.39, 0.41, 0.40, 100000, true)
	if _, err := c.Submit(1, "KX-TEST", "buy", 100, "market", nil, ""); err != nil {
		t.Fatal(err)
	}
	before, _ := c.Snapshot(5, 0)
	cashBefore := before.Agents[0].Cash

	if err := c.Settle("KX-TEST", true); err != nil {
		t.Fatal(err)
	}
	after, _ := c.Snapshot(5, 0)
	if len(after.Agents[0].Positions) != 0 {
		t.Error("the position should be closed by settlement")
	}
	// 100 contracts resolving YES pay $100.
	if got := after.Agents[0].Cash - cashBefore; got < 99.9 || got > 100.1 {
		t.Errorf("settlement paid %v, want 100", got)
	}
}

func TestAnUnknownSymbolIsAnErrorNotASilentNoOp(t *testing.T) {
	c := newClient(t)
	_ = c.Init([]InstrumentSpec{{Symbol: "BTC-USD", Class: "crypto"}}, nil, false)
	if err := c.UpdateMarket("DOGE-USD", 1, 1, 2, 1.5, 10, true); err == nil {
		t.Error("quoting an unknown symbol should be an error")
	}
	if _, err := c.Submit(1, "DOGE-USD", "buy", 1, "market", nil, ""); err == nil {
		t.Error("trading an unknown symbol should be an error")
	}
}

func TestUsingAClosedClientReportsItClearly(t *testing.T) {
	c := newClient(t)
	_ = c.Close()
	if err := c.Ping(); err == nil {
		t.Error("a closed client should refuse commands")
	}
}
