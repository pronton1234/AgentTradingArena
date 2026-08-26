// Package ws fans market data, trades and agent reasoning out to browsers.
//
// One hub, many clients, topic subscriptions. The interesting decision here is
// the backpressure policy: a browser that cannot keep up must not be able to
// slow down the arena, so the hub never blocks on a slow client. What it drops
// depends on the topic — a stale price is worthless and the next one is along
// in a moment, but a dropped reasoning event is gone forever and it is the
// thing a viewer actually came to read.
package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Topics a client can subscribe to. Prices and books are per-symbol suffixed,
// e.g. "prices:BTC-USD".
const (
	TopicPrices      = "prices"
	TopicBook        = "book"
	TopicTrades      = "trades"
	TopicReasoning   = "reasoning"
	TopicLeaderboard = "leaderboard"
	TopicStatus      = "status"
)

// Message is one frame on the wire.
type Message struct {
	Topic string          `json:"topic"`
	Ts    int64           `json:"ts"`
	Data  json.RawMessage `json:"data"`
}

// Droppable reports whether a topic may be discarded under backpressure.
//
// Prices and books are snapshots: the next one supersedes this one, so dropping
// is the correct behaviour. Reasoning, trades and leaderboard updates are
// events — each one is unique and a viewer who missed one has a gap.
func Droppable(topic string) bool {
	switch topicKind(topic) {
	case TopicPrices, TopicBook:
		return true
	default:
		return false
	}
}

func topicKind(topic string) string {
	for i := 0; i < len(topic); i++ {
		if topic[i] == ':' {
			return topic[:i]
		}
	}
	return topic
}

type client struct {
	conn *websocket.Conn
	send chan Message
	// Topics this client wants. Empty means everything.
	mu     sync.RWMutex
	topics map[string]bool
	log    *slog.Logger
	// Counts frames dropped for this client, surfaced on disconnect so a
	// struggling viewer is visible rather than silently degraded.
	dropped int
}

func (c *client) wants(topic string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.topics) == 0 {
		return true
	}
	if c.topics[topic] {
		return true
	}
	// A subscription to "prices" implies every "prices:SYMBOL".
	return c.topics[topicKind(topic)]
}

func (c *client) setTopics(topics []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.topics = make(map[string]bool, len(topics))
	for _, t := range topics {
		c.topics[t] = true
	}
}

type Hub struct {
	log      *slog.Logger
	upgrader websocket.Upgrader

	mu      sync.RWMutex
	clients map[*client]struct{}

	// A short replay buffer per topic, so a browser that connects mid-session
	// immediately has something to render rather than an empty page until the
	// next tick — which, at a 30-second cadence, is a long time to look at
	// nothing.
	backfillMu sync.RWMutex
	backfill   map[string][]Message
	backfillN  int
}

func NewHub(log *slog.Logger, allowedOrigins []string) *Hub {
	allowed := make(map[string]bool, len(allowedOrigins))
	wildcard := false
	for _, o := range allowedOrigins {
		if o == "*" {
			wildcard = true
		}
		allowed[o] = true
	}
	return &Hub{
		log:       log,
		clients:   map[*client]struct{}{},
		backfill:  map[string][]Message{},
		backfillN: 50,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 16384,
			// The default CheckOrigin accepts everything, which would let any
			// page on the internet open a socket to a developer's local arena.
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				if origin == "" {
					// Non-browser clients (curl, a test) send no Origin.
					return true
				}
				if wildcard || allowed[origin] {
					return true
				}
				// Same-origin is always allowed. The platform serves the
				// dashboard itself in production, so the page's origin is this
				// server — and requiring that to be listed in the CORS
				// allowlist as well is a configuration trap: the site loads,
				// the REST calls work, and only the socket silently fails.
				return sameOrigin(origin, r.Host)
			},
		},
	}
}

// sameOrigin reports whether an Origin header refers to this server.
func sameOrigin(origin, host string) bool {
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return parsed.Host == host
}

func (h *Hub) Clients() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Publish sends a message to every subscribed client.
func (h *Hub) Publish(topic string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		h.log.Error("could not encode a broadcast", "topic", topic, "err", err)
		return
	}
	msg := Message{Topic: topic, Ts: time.Now().UnixNano(), Data: raw}

	h.remember(msg)

	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if !c.wants(topic) {
			continue
		}
		select {
		case c.send <- msg:
		default:
			// The client's buffer is full.
			if Droppable(topic) {
				c.dropped++
				continue
			}
			// For events we cannot lose, make room by discarding the oldest
			// queued frame rather than either blocking the arena or dropping
			// the new event.
			select {
			case <-c.send:
				c.dropped++
			default:
			}
			select {
			case c.send <- msg:
			default:
				c.dropped++
			}
		}
	}
}

func (h *Hub) remember(msg Message) {
	if topicKind(msg.Topic) == TopicBook {
		// Books are large and only the latest matters; keeping a history of
		// them would dominate the buffer for no benefit.
		h.backfillMu.Lock()
		h.backfill[msg.Topic] = []Message{msg}
		h.backfillMu.Unlock()
		return
	}
	h.backfillMu.Lock()
	defer h.backfillMu.Unlock()
	buf := append(h.backfill[msg.Topic], msg)
	if len(buf) > h.backfillN {
		buf = buf[len(buf)-h.backfillN:]
	}
	h.backfill[msg.Topic] = buf
}

func (h *Hub) backfillFor(c *client) []Message {
	h.backfillMu.RLock()
	defer h.backfillMu.RUnlock()
	var out []Message
	for topic, msgs := range h.backfill {
		if !c.wants(topic) {
			continue
		}
		out = append(out, msgs...)
	}
	return out
}

type subscribeCommand struct {
	Action string   `json:"action"`
	Topics []string `json:"topics"`
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.log.Debug("websocket upgrade failed", "err", err)
		return
	}

	c := &client{
		conn: conn,
		// Deep enough to absorb a burst, shallow enough that a stalled client
		// is noticed quickly rather than accumulating minutes of stale frames.
		send:   make(chan Message, 256),
		topics: map[string]bool{},
		log:    h.log,
	}
	// A client that names no topics gets everything, which is what a dashboard
	// wants and what makes the socket usable from a one-line curl.
	if topics := r.URL.Query()["topic"]; len(topics) > 0 {
		c.setTopics(topics)
	}

	h.mu.Lock()
	h.clients[c] = struct{}{}
	count := len(h.clients)
	h.mu.Unlock()
	h.log.Debug("websocket connected", "clients", count)

	ctx, cancel := context.WithCancel(r.Context())
	go h.writePump(ctx, cancel, c)
	h.readPump(cancel, c)

	h.mu.Lock()
	delete(h.clients, c)
	remaining := len(h.clients)
	h.mu.Unlock()
	if c.dropped > 0 {
		h.log.Info("websocket disconnected", "clients", remaining, "dropped_frames", c.dropped)
	} else {
		h.log.Debug("websocket disconnected", "clients", remaining)
	}
}

// readPump handles subscription changes and keeps the connection alive.
func (h *Hub) readPump(cancel context.CancelFunc, c *client) {
	defer func() {
		cancel()
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(8 << 10)
	_ = c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var cmd subscribeCommand
		if err := json.Unmarshal(raw, &cmd); err != nil {
			continue
		}
		if cmd.Action == "subscribe" {
			c.setTopics(cmd.Topics)
			for _, msg := range h.backfillFor(c) {
				select {
				case c.send <- msg:
				default:
				}
			}
		}
	}
}

func (h *Hub) writePump(ctx context.Context, cancel context.CancelFunc, c *client) {
	// Ping regularly: without it, a connection through a proxy that has quietly
	// died looks identical to one that is simply idle.
	ping := time.NewTicker(30 * time.Second)
	defer func() {
		ping.Stop()
		cancel()
		_ = c.conn.Close()
	}()

	// Send whatever the session already has, so a browser opening mid-session
	// paints immediately.
	for _, msg := range h.backfillFor(c) {
		if err := writeJSON(c, msg); err != nil {
			return
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-c.send:
			if err := writeJSON(c, msg); err != nil {
				return
			}
		case <-ping.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func writeJSON(c *client, msg Message) error {
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteJSON(msg)
}
