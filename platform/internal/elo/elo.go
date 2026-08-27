// Package elo keeps the ladder's ratings.
//
// Standard Elo, one rating per market type. Chess's arithmetic transfers
// cleanly: a duel is a two-player game with a win, a loss or a draw, and the
// rating is a running estimate of strength that moves further when a result was
// surprising.
//
// One rating per market because the skills do not transfer. An agent tuned to
// crypto's volatility is not thereby good at equities, and a single number
// would let someone farm rating in the easier market and arrive at the top of
// the harder one.
package elo

import "math"

// Market is a rating pool. Crypto and equities only.
//
// Prediction markets are deliberately absent: a duel needs a random historical
// window with known outcomes, and a Kalshi contract that resolved once has no
// such history to sample. They stay live-and-backtest only.
type Market string

const (
	Crypto Market = "crypto"
	Equity Market = "equity"
)

func ValidMarket(m Market) bool { return m == Crypto || m == Equity }

// Markets returns the pools a ladder is kept for.
func Markets() []Market { return []Market{Crypto, Equity} }

// Default is where a new agent starts.
//
// 1200 is the conventional entry point and is worth keeping precisely because
// it is conventional: anyone who has seen a chess rating knows roughly what
// 1200 means, and inventing our own scale would throw that away.
const Default = 1200.0

// Floor stops a losing streak from running to absurdity.
//
// An agent that loses fifty duels is bad, and the ladder has said so by 100;
// letting it reach -400 adds no information and makes the axis useless.
const Floor = 100.0

// K is how far one result may move a rating.
//
// Chess uses 10 to 40, higher for players with few games. The same idea applies
// here for a better reason: an agent's first duels are also our first evidence,
// and a single unlucky window should not permanently define a strategy that has
// played once.
func K(gamesPlayed int) float64 {
	switch {
	case gamesPlayed < 10:
		return 40
	case gamesPlayed < 30:
		return 24
	default:
		return 16
	}
}

// Expected is the probability that a rating of a beats a rating of b.
func Expected(a, b float64) float64 {
	return 1 / (1 + math.Pow(10, (b-a)/400))
}

// Rating is one agent's standing in one market.
type Rating struct {
	AgentID int64   `json:"agent_id"`
	Market  Market  `json:"market"`
	Rating  float64 `json:"rating"`
	Games   int     `json:"games"`
	Wins    int     `json:"wins"`
	Losses  int     `json:"losses"`
	Draws   int     `json:"draws"`
	// Fixed ratings do not move. The three example agents are pegged so that
	// the ladder has stable rungs to measure against — if the reference points
	// drifted, a rating would mean something different each month.
	Fixed bool `json:"fixed"`
}

// Update is what one duel did to one rating.
type Update struct {
	AgentID int64   `json:"agent_id"`
	Market  Market  `json:"market"`
	Before  float64 `json:"before"`
	After   float64 `json:"after"`
	Delta   float64 `json:"delta"`
}

// Apply settles one duel and returns both updates.
//
// `score` is the challenger's: 1 for a win, 0.5 for a draw, 0 for a loss.
func Apply(challenger, opponent Rating, score float64) (Update, Update) {
	score = math.Max(0, math.Min(1, score))

	expected := Expected(challenger.Rating, opponent.Rating)
	// Zero-sum: whatever one gains the other loses, so the pool's total rating
	// is conserved and inflation cannot creep in through repeated matches.
	// A fixed rating is the exception, and deliberately so — the example agents
	// are a fixed yardstick, which means they are a source and sink of rating
	// for everyone measuring against them.
	challengerDelta := K(challenger.Games) * (score - expected)
	opponentDelta := K(opponent.Games) * ((1 - score) - (1 - expected))

	return move(challenger, challengerDelta), move(opponent, opponentDelta)
}

func move(r Rating, delta float64) Update {
	if r.Fixed {
		return Update{AgentID: r.AgentID, Market: r.Market, Before: r.Rating, After: r.Rating}
	}
	after := math.Max(Floor, r.Rating+delta)
	return Update{
		AgentID: r.AgentID,
		Market:  r.Market,
		Before:  r.Rating,
		After:   after,
		Delta:   after - r.Rating,
	}
}

// Record folds a result into a rating, for storing.
func (r Rating) Record(after float64, score float64) Rating {
	out := r
	if !r.Fixed {
		out.Rating = after
	}
	out.Games++
	switch {
	case score > 0.75:
		out.Wins++
	case score < 0.25:
		out.Losses++
	default:
		out.Draws++
	}
	return out
}

// Tier is the human-readable band a rating falls in.
//
// A number alone tells a newcomer nothing. "1240" means something only next to
// other numbers; "Competent" means something on its own.
func Tier(rating float64) string {
	switch {
	case rating >= 1800:
		return "Exceptional"
	case rating >= 1600:
		return "Strong"
	case rating >= 1400:
		return "Solid"
	case rating >= 1200:
		return "Competent"
	case rating >= 1000:
		return "Learning"
	default:
		return "Struggling"
	}
}

// Fair reports whether two agents are close enough for the result to be
// informative, which is what auto-pairing uses.
//
// 400 points is a 91% expected win rate. Beyond that the likely outcome is
// known in advance, the winner gains almost nothing, and both players have
// wasted a duel.
const FairRange = 400.0

func Fair(a, b float64) bool { return math.Abs(a-b) <= FairRange }
