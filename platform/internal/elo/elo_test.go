package elo

import (
	"math"
	"testing"
)

func rating(id int64, value float64, games int) Rating {
	return Rating{AgentID: id, Market: Crypto, Rating: value, Games: games}
}

func TestBeatingAStrongerOpponentGainsMore(t *testing.T) {
	// The whole point of Elo: a result is worth what it was surprising.
	underdog, _ := Apply(rating(1, 1200, 50), rating(2, 1600, 50), 1)
	favourite, _ := Apply(rating(1, 1600, 50), rating(2, 1200, 50), 1)

	if underdog.Delta <= favourite.Delta {
		t.Fatalf("upset gained %.1f, expected win gained %.1f", underdog.Delta, favourite.Delta)
	}
}

func TestARatingIsZeroSum(t *testing.T) {
	// Otherwise repeated matches inflate the pool and a rating means less each
	// month than it did the last.
	a, b := Apply(rating(1, 1350, 50), rating(2, 1420, 50), 1)
	if math.Abs(a.Delta+b.Delta) > 1e-9 {
		t.Fatalf("the pool gained %.6f points from one duel", a.Delta+b.Delta)
	}
}

func TestADrawMovesBothTowardsEachOther(t *testing.T) {
	stronger, weaker := Apply(rating(1, 1600, 50), rating(2, 1200, 50), 0.5)
	if stronger.Delta >= 0 {
		t.Fatalf("drawing with a much weaker agent gained %.1f", stronger.Delta)
	}
	if weaker.Delta <= 0 {
		t.Fatalf("drawing with a much stronger agent lost %.1f", weaker.Delta)
	}
}

func TestAnEvenMatchDrawnMovesNobody(t *testing.T) {
	a, b := Apply(rating(1, 1400, 50), rating(2, 1400, 50), 0.5)
	if math.Abs(a.Delta) > 1e-9 || math.Abs(b.Delta) > 1e-9 {
		t.Fatalf("an even draw moved ratings by %.6f and %.6f", a.Delta, b.Delta)
	}
}

func TestANewAgentMovesFasterThanAnEstablishedOne(t *testing.T) {
	// Early duels are also our first evidence. One unlucky window should not
	// permanently define a strategy that has played once.
	fresh, _ := Apply(rating(1, 1200, 0), rating(2, 1200, 0), 1)
	veteran, _ := Apply(rating(1, 1200, 100), rating(2, 1200, 100), 1)
	if fresh.Delta <= veteran.Delta {
		t.Fatalf("new agent moved %.1f, veteran moved %.1f", fresh.Delta, veteran.Delta)
	}
	if K(0) != 40 || K(15) != 24 || K(200) != 16 {
		t.Fatal("the K schedule changed without the test being updated")
	}
}

func TestAFixedRatingNeverMoves(t *testing.T) {
	// The example agents are the ladder's yardstick. If they drifted, a rating
	// would mean something different each month.
	example := Rating{AgentID: 9, Market: Crypto, Rating: 1500, Games: 40, Fixed: true}
	challenger, opponent := Apply(rating(1, 1200, 5), example, 1)

	if opponent.After != 1500 || opponent.Delta != 0 {
		t.Fatalf("a fixed rating moved to %.1f", opponent.After)
	}
	if challenger.Delta <= 0 {
		t.Fatal("beating a fixed-rating agent gained nothing")
	}
}

func TestARatingCannotFallThroughTheFloor(t *testing.T) {
	// By 100 the ladder has finished saying this agent is bad.
	r := rating(1, Floor, 100)
	for i := 0; i < 50; i++ {
		update, _ := Apply(r, rating(2, 2000, 100), 0)
		r.Rating = update.After
	}
	if r.Rating < Floor {
		t.Fatalf("rating fell to %.1f", r.Rating)
	}
}

func TestExpectedScoreIsSymmetricAndSane(t *testing.T) {
	if math.Abs(Expected(1500, 1500)-0.5) > 1e-9 {
		t.Fatal("equal ratings are not an even match")
	}
	if math.Abs(Expected(1600, 1200)+Expected(1200, 1600)-1) > 1e-9 {
		t.Fatal("expectations do not sum to one")
	}
	// The textbook figure: 400 points is roughly a 10-to-1 favourite.
	if e := Expected(1600, 1200); e < 0.90 || e > 0.92 {
		t.Fatalf("400 points gives %.3f, expected about 0.909", e)
	}
}

func TestScoresOutsideZeroToOneAreClamped(t *testing.T) {
	a, _ := Apply(rating(1, 1200, 50), rating(2, 1200, 50), 99)
	b, _ := Apply(rating(1, 1200, 50), rating(2, 1200, 50), 1)
	if math.Abs(a.Delta-b.Delta) > 1e-9 {
		t.Fatal("a nonsense score was not clamped to a win")
	}
}

func TestRecordCountsTheRightOutcome(t *testing.T) {
	base := rating(1, 1200, 0)
	if got := base.Record(1250, 1); got.Wins != 1 || got.Games != 1 || got.Rating != 1250 {
		t.Fatalf("win recorded as %+v", got)
	}
	if got := base.Record(1150, 0); got.Losses != 1 {
		t.Fatalf("loss recorded as %+v", got)
	}
	if got := base.Record(1200, 0.5); got.Draws != 1 {
		t.Fatalf("draw recorded as %+v", got)
	}
}

func TestRecordKeepsAFixedRatingFixedButStillCountsTheGame(t *testing.T) {
	// An example agent's record is worth showing even though its number does
	// not move.
	fixed := Rating{AgentID: 9, Rating: 1500, Fixed: true}
	got := fixed.Record(1600, 1)
	if got.Rating != 1500 {
		t.Fatalf("a fixed rating changed to %.1f", got.Rating)
	}
	if got.Games != 1 || got.Wins != 1 {
		t.Fatalf("the game was not recorded: %+v", got)
	}
}

func TestOnlyCryptoAndEquitiesHaveLadders(t *testing.T) {
	// Prediction markets need a random historical window with a known outcome,
	// and a contract that resolved once has no such history.
	if !ValidMarket(Crypto) || !ValidMarket(Equity) {
		t.Fatal("a real market was rejected")
	}
	for _, m := range []Market{"event", "prediction", "", "kalshi"} {
		if ValidMarket(m) {
			t.Errorf("%q was accepted as a ladder", m)
		}
	}
	if len(Markets()) != 2 {
		t.Fatalf("Markets() returned %v", Markets())
	}
}

func TestTiersAreOrderedAndCoverEveryRating(t *testing.T) {
	// A number alone tells a newcomer nothing.
	seen := map[string]bool{}
	previous := ""
	for r := 0.0; r <= 2400; r += 25 {
		tier := Tier(r)
		if tier == "" {
			t.Fatalf("rating %.0f has no tier", r)
		}
		if tier != previous {
			if seen[tier] {
				t.Fatalf("tier %q reappeared after %q, so the bands are not ordered", tier, previous)
			}
			seen[tier] = true
			previous = tier
		}
	}
	if Tier(Default) != "Competent" {
		t.Fatalf("a new agent starts as %q", Tier(Default))
	}
}

func TestFairPairingRefusesAMismatch(t *testing.T) {
	// Beyond 400 points the result is known in advance and both players have
	// wasted a duel.
	if !Fair(1200, 1400) {
		t.Error("a 200-point gap was called unfair")
	}
	if Fair(1200, 1700) {
		t.Error("a 500-point gap was called fair")
	}
	if !Fair(1700, 1300) || !Fair(1300, 1700) {
		t.Error("fairness is not symmetric")
	}
}

func TestALongRunOfDuelsConvergesOnTheBetterAgent(t *testing.T) {
	// The property that makes a ladder worth having: if one agent really is
	// better, enough duels should say so.
	good := rating(1, Default, 0)
	bad := rating(2, Default, 0)

	// The stronger agent wins 70% of the time, in a fixed repeating pattern so
	// the test cannot flake.
	pattern := []float64{1, 1, 1, 0, 1, 1, 1, 0, 1, 0}
	for i := 0; i < 200; i++ {
		g, b := Apply(good, bad, pattern[i%len(pattern)])
		good.Rating, bad.Rating = g.After, b.After
		good.Games++
		bad.Games++
	}
	if good.Rating <= bad.Rating {
		t.Fatalf("the better agent ended on %.0f against %.0f", good.Rating, bad.Rating)
	}
	if good.Rating-bad.Rating < 100 {
		t.Fatalf("200 duels separated them by only %.0f points", good.Rating-bad.Rating)
	}
}
