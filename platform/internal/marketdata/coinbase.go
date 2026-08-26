package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Coinbase streams live crypto quotes from the exchange's public feed.
//
// Read-only market data, no authentication, no account. The platform never
// places an order anywhere outside its own simulator; this is a price source
// and nothing more.
type Coinbase struct {
	URL     string
	Pairs   []string
	Log     *slog.Logger
	// Volume accumulates between arena ticks and resets when read, so the fill
	// model's participation cap sees the volume of the interval rather than the
	// exchange's 24-hour figure.
	mu       sync.Mutex
	interval map[string]float64
}

func NewCoinbase(url string, pairs []string, log *slog.Logger) *Coinbase {
	return &Coinbase{URL: url, Pairs: pairs, Log: log, interval: map[string]float64{}}
}

func (c *Coinbase) Name() string      { return "coinbase" }
func (c *Coinbase) Symbols() []string { return c.Pairs }

type coinbaseSubscribe struct {
	Type       string   `json:"type"`
	ProductIDs []string `json:"product_ids"`
	Channels   []string `json:"channels"`
}

type coinbaseTicker struct {
	Type      string `json:"type"`
	ProductID string `json:"product_id"`
	Price     string `json:"price"`
	BestBid   string `json:"best_bid"`
	BestAsk   string `json:"best_ask"`
	LastSize  string `json:"last_size"`
	Time      string `json:"time"`
	Message   string `json:"message"`
	Reason    string `json:"reason"`
}

func (c *Coinbase) Run(ctx context.Context, out chan<- model.Tick) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.stream(ctx, out)
		if ctx.Err() != nil {
			return nil
		}
		c.Log.Warn("coinbase feed dropped; reconnecting", "err", err, "in", backoff)

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		// Exponential backoff, capped. Hammering an exchange's public endpoint
		// after a disconnect is how an IP gets blocked.
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (c *Coinbase) stream(ctx context.Context, out chan<- model.Tick) error {
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, _, err := dialer.DialContext(ctx, c.URL, nil)
	if err != nil {
		return fmt.Errorf("dialing %s: %w", c.URL, err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(coinbaseSubscribe{
		Type:       "subscribe",
		ProductIDs: c.Pairs,
		Channels:   []string{"ticker"},
	}); err != nil {
		return fmt.Errorf("subscribing: %w", err)
	}
	c.Log.Info("coinbase feed connected", "pairs", c.Pairs)

	// Close the connection when the context ends so the blocking read below
	// returns instead of hanging until the exchange times us out.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	for {
		// A feed that has gone quiet is indistinguishable from a healthy one
		// without a deadline, and reconnecting is cheap.
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}

		var msg coinbaseTicker
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "error":
			return fmt.Errorf("coinbase error: %s %s", msg.Message, msg.Reason)
		case "ticker":
		default:
			continue
		}

		bid := parseFloat(msg.BestBid)
		ask := parseFloat(msg.BestAsk)
		last := parseFloat(msg.Price)
		if last <= 0 {
			continue
		}
		// A crossed or missing quote is a malformed message, not a trading
		// opportunity. Synthesize a tight spread rather than passing it through.
		if bid <= 0 || ask <= 0 || bid >= ask {
			half := last * 0.0002
			bid, ask = last-half, last+half
		}

		size := parseFloat(msg.LastSize)
		c.mu.Lock()
		c.interval[msg.ProductID] += size
		volume := c.interval[msg.ProductID]
		c.mu.Unlock()

		ts := time.Now().UnixNano()
		if parsed, err := time.Parse(time.RFC3339Nano, msg.Time); err == nil {
			ts = parsed.UnixNano()
		}

		send(ctx, out, model.Tick{
			Symbol: msg.ProductID,
			TsNano: ts,
			Bid:    bid,
			Ask:    ask,
			Last:   last,
			Volume: volume,
			Open:   true,
		})
	}
}

// TakeIntervalVolume returns and resets the volume accumulated since the last
// call, which is what the fill model's participation cap should be measured
// against.
func (c *Coinbase) TakeIntervalVolume(symbol string) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.interval[symbol]
	c.interval[symbol] = 0
	return v
}

func parseFloat(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
