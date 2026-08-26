// Package liveengine drives the long-lived Rust engine process.
//
// The arena owns the clock, the agents and the risk policy; the engine owns the
// book, the fills and the accounting. Keeping that split means the live arena
// and the backtest runner execute against the *same* matching code, which is
// what makes a backtest predictive of anything.
//
// The transport is newline-delimited JSON over the process's stdin and stdout,
// one response per command correlated by id. At a few commands per second the
// encoding is not the bottleneck, and a protocol you can drive by hand from a
// shell is worth more here than wire efficiency.
package liveengine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"time"
)

var ErrClosed = errors.New("engine process is not running")

type Client struct {
	path string
	log  *slog.Logger

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner

	// One command at a time. The protocol is request/response over a single
	// pipe, so serializing here is simpler and no slower than correlating
	// concurrent commands by id — the arena is not command-rate bound.
	mu     sync.Mutex
	nextID uint64
	closed bool
}

func New(enginePath string, log *slog.Logger) *Client {
	return &Client{path: enginePath, log: log}
}

func (c *Client) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil {
		return errors.New("already started")
	}

	cmd := exec.CommandContext(ctx, c.path, "live")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s live: %w", c.path, err)
	}

	// Drain stderr into the log. Not draining it would block the engine as soon
	// as the pipe buffer filled.
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			c.log.Debug("engine", "line", sc.Text())
		}
	}()

	sc := bufio.NewScanner(stdout)
	// A snapshot carries every instrument's book and every agent's positions;
	// the default 64KB scanner buffer is not enough and the failure mode is a
	// truncated line that fails to parse.
	sc.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)

	c.cmd, c.stdin, c.stdout = cmd, stdin, sc
	c.closed = false
	return nil
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd == nil || c.closed {
		return nil
	}
	c.closed = true
	// Closing stdin ends the engine's read loop, which is a clean exit rather
	// than a signal.
	_ = c.stdin.Close()

	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.log.Warn("engine did not exit cleanly; killing")
		_ = c.cmd.Process.Kill()
		<-done
	}
	return nil
}

type response struct {
	ID    uint64          `json:"id"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error string          `json:"error"`
}

// call sends one command and reads its response.
func (c *Client) call(cmd map[string]any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd == nil || c.closed {
		return nil, ErrClosed
	}

	c.nextID++
	cmd["id"] = c.nextID

	payload, err := json.Marshal(cmd)
	if err != nil {
		return nil, err
	}
	if _, err := c.stdin.Write(append(payload, '\n')); err != nil {
		c.closed = true
		return nil, fmt.Errorf("writing to engine: %w", err)
	}

	if !c.stdout.Scan() {
		c.closed = true
		if err := c.stdout.Err(); err != nil {
			return nil, fmt.Errorf("reading from engine: %w", err)
		}
		return nil, fmt.Errorf("engine closed its output: %w", ErrClosed)
	}

	var resp response
	if err := json.Unmarshal(c.stdout.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("undecodable engine response: %w", err)
	}
	if resp.ID != c.nextID {
		// Responses are strictly ordered, so a mismatch means the streams have
		// desynchronised and every later response would be wrong too.
		c.closed = true
		return nil, fmt.Errorf("engine response out of order: got id %d, want %d", resp.ID, c.nextID)
	}
	if !resp.OK {
		return nil, fmt.Errorf("engine: %s", resp.Error)
	}
	return resp.Data, nil
}

// --- commands --------------------------------------------------------------

type InstrumentSpec struct {
	Symbol     string  `json:"symbol"`
	Class      string  `json:"class"`
	Venue      string  `json:"venue,omitempty"`
	TickSize   float64 `json:"tick_size,omitempty"`
	LotSize    float64 `json:"lot_size,omitempty"`
	Expiry     int64   `json:"expiry,omitempty"`
	EventTitle string  `json:"event_title,omitempty"`
}

func (c *Client) Init(instruments []InstrumentSpec, fillModel json.RawMessage, enforceCash bool) error {
	cmd := map[string]any{
		"cmd":          "init",
		"instruments":  instruments,
		"enforce_cash": enforceCash,
	}
	if len(fillModel) > 0 {
		cmd["fill_model"] = fillModel
	}
	_, err := c.call(cmd)
	return err
}

func (c *Client) RegisterAgent(agentID uint32, startingCash float64) error {
	_, err := c.call(map[string]any{
		"cmd": "register_agent", "agent_id": agentID, "starting_cash": startingCash,
	})
	return err
}

func (c *Client) UpdateMarket(symbol string, tsNano int64, bid, ask, last, volume float64, open bool) error {
	_, err := c.call(map[string]any{
		"cmd": "market", "symbol": symbol, "ts": tsNano,
		"bid": bid, "ask": ask, "last": last, "volume": volume, "is_open": open,
	})
	return err
}

type SubmitResult struct {
	OrderID  uint64          `json:"order_id"`
	Resting  float64         `json:"resting"`
	Rejected json.RawMessage `json:"rejected"`
	Fills    []Fill          `json:"fills"`
}

type Fill struct {
	Ts          int64   `json:"ts"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	Qty         float64 `json:"qty"`
	Price       float64 `json:"price"`
	Fee         float64 `json:"fee"`
	RealizedPnL float64 `json:"realized_pnl"`
	VsAgent     bool    `json:"vs_agent"`
}

func (c *Client) Submit(agentID uint32, symbol, side string, qty float64, orderType string, limitPrice *float64, tif string) (SubmitResult, error) {
	cmd := map[string]any{
		"cmd": "submit", "agent_id": agentID, "symbol": symbol,
		"side": side, "qty": qty, "order_type": orderType,
	}
	if limitPrice != nil {
		cmd["limit_price"] = *limitPrice
	}
	if tif != "" {
		cmd["tif"] = tif
	}
	raw, err := c.call(cmd)
	if err != nil {
		return SubmitResult{}, err
	}
	var out SubmitResult
	return out, json.Unmarshal(raw, &out)
}

// PushBar appends a completed bar to the engine's rolling history.
//
// The arena aggregates ticks into bars over its own interval and pushes them
// here so the engine computes every indicator with the same code the backtest
// uses. Recomputing them in Go would let a momentum agent see one number live
// and a different one in a backtest of the identical period.
func (c *Client) PushBar(symbol string, tsNano int64, o, h, l, cl, volume float64) error {
	_, err := c.call(map[string]any{
		"cmd": "bar", "symbol": symbol, "ts": tsNano,
		"open": o, "high": h, "low": l, "close": cl, "volume": volume,
	})
	return err
}

func (c *Client) Cancel(agentID uint32, orderID uint64) error {
	_, err := c.call(map[string]any{"cmd": "cancel", "agent_id": agentID, "order_id": orderID})
	return err
}

func (c *Client) Halt(agentID uint32) error {
	_, err := c.call(map[string]any{"cmd": "halt", "agent_id": agentID})
	return err
}

func (c *Client) Settle(symbol string, resolvedYes bool) error {
	_, err := c.call(map[string]any{"cmd": "settle", "symbol": symbol, "resolved_yes": resolvedYes})
	return err
}

// --- snapshot --------------------------------------------------------------

type Snapshot struct {
	Ts          int64              `json:"ts"`
	Instruments []InstrumentState  `json:"instruments"`
	Agents      []AgentState       `json:"agents"`
	Trades      []Trade            `json:"trades"`
	TapeLen     int                `json:"tape_len"`
	Marks       map[string]float64 `json:"marks"`
}

type InstrumentState struct {
	Symbol     string  `json:"symbol"`
	Class      string  `json:"class"`
	Settlement string  `json:"settlement"`
	TickSize   float64 `json:"tick_size"`
	LotSize    float64 `json:"lot_size"`
	Venue      string  `json:"venue"`
	IsOpen     bool    `json:"is_open"`
	Shortable  bool    `json:"shortable"`
	Expiry     *int64  `json:"expiry"`
	Bid        float64 `json:"bid"`
	Ask        float64 `json:"ask"`
	Last       float64 `json:"last"`
	Mid        float64 `json:"mid"`
	Volume     float64 `json:"volume"`
	SpreadFrac float64 `json:"spread_frac"`
	Book       *Book   `json:"book"`
	// Computed engine-side so every agent sees the same numbers.
	Technicals json.RawMessage `json:"technicals"`
	History    []HistoryBar    `json:"history"`
}

type HistoryBar struct {
	Ts     int64   `json:"ts"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
}

type Book struct {
	Bids [][2]float64 `json:"bids"`
	Asks [][2]float64 `json:"asks"`
}

type AgentState struct {
	AgentID         uint32      `json:"agent_id"`
	Cash            float64     `json:"cash"`
	Equity          float64     `json:"equity"`
	StartingCash    float64     `json:"starting_cash"`
	RealizedPnL     float64     `json:"realized_pnl"`
	UnrealizedPnL   float64     `json:"unrealized_pnl"`
	GrossExposure   float64     `json:"gross_exposure"`
	NetExposure     float64     `json:"net_exposure"`
	FeesPaid        float64     `json:"fees_paid"`
	Positions       []Position  `json:"positions"`
	OpenOrders      []OpenOrder `json:"open_orders"`
	RecentTrades    []Fill      `json:"recent_trades"`
	RoundTrips      int         `json:"round_trips"`
	AgentVsAgentFills int       `json:"agent_vs_agent_fills"`
}

type Position struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	AvgPrice      float64 `json:"avg_price"`
	Mark          float64 `json:"mark"`
	UnrealizedPnL float64 `json:"unrealized_pnl"`
	RealizedPnL   float64 `json:"realized_pnl"`
	Notional      float64 `json:"notional"`
}

type OpenOrder struct {
	OrderID   uint64  `json:"order_id"`
	Symbol    string  `json:"symbol"`
	Side      string  `json:"side"`
	Qty       float64 `json:"qty"`
	Remaining float64 `json:"remaining"`
	Price     float64 `json:"price"`
	Ts        int64   `json:"ts"`
}

type Trade struct {
	Ts         int64   `json:"ts"`
	Symbol     string  `json:"symbol"`
	Price      float64 `json:"price"`
	Qty        float64 `json:"qty"`
	Side       string  `json:"side"`
	TakerAgent uint32  `json:"taker_agent"`
	MakerAgent uint32  `json:"maker_agent"`
	VsAgent    bool    `json:"vs_agent"`
}

// Snapshot reads engine state. `sinceTrade` is a cursor into the tape, so the
// caller streams new trades rather than re-reading the whole session.
func (c *Client) Snapshot(depth, sinceTrade int) (*Snapshot, error) {
	raw, err := c.call(map[string]any{"cmd": "snapshot", "depth": depth, "since_trade": sinceTrade})
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) Ping() error {
	_, err := c.call(map[string]any{"cmd": "ping"})
	return err
}
