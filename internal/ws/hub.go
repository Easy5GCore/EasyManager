// Package ws implements the WebSocket hub that pushes live events (job
// progress, the cluster's live view) to the UI.
//
// Clients subscribe to topics such as "jobs", "job:42" or "cluster". The
// hub only fans out events;
// what a client may subscribe to is checked by the API layer through
// the Authorizer.
package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Event is pushed to subscribers of Topic.
type Event struct {
	Topic string    `json:"topic"`
	Type  string    `json:"type"`
	TS    time.Time `json:"ts"`
	Data  any       `json:"data,omitempty"`
}

// Authorizer decides whether a connection may subscribe to a topic.
type Authorizer func(topic string) bool

// StreamStarter starts an on-demand stream for a topic (e.g. a journald
// follow for "logs:<unit>") and returns a stop function. It's called when
// the first subscriber joins and stopped when the last leaves.
type StreamStarter func(ctx context.Context, topic string, emit func(Event)) (stop func(), err error)

// Hub fans out events to subscribed clients.
type Hub struct {
	log *slog.Logger

	mu      sync.Mutex
	clients map[*client]struct{}
	streams map[string]*stream // topic -> running on-demand stream
	starter StreamStarter
	// byPrefix are the starters of topic families ("status:epdg-"), tried before the general starter.
	byPrefix map[string]StreamStarter
}

type stream struct {
	stop func()
	refs int
}

type client struct {
	conn   *websocket.Conn
	send   chan Event
	topics map[string]bool
	authz  Authorizer
}

// NewHub returns a hub.
func NewHub(log *slog.Logger) *Hub {
	return &Hub{log: log, clients: map[*client]struct{}{}, streams: map[string]*stream{}}
}

// SetStreamStarter installs the on-demand stream factory.
func (h *Hub) SetStreamStarter(s StreamStarter) { h.starter = s }

// HandleTopics installs the on-demand stream factory of the topics that start with prefix. Each family is
// independent: installing one never replaces another's (or the general starter).
func (h *Hub) HandleTopics(prefix string, s StreamStarter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byPrefix == nil {
		h.byPrefix = map[string]StreamStarter{}
	}
	h.byPrefix[prefix] = s
}

// Subscribers is how many clients are subscribed to topic now.
func (h *Hub) Subscribers(topic string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.clients {
		if c.topics[topic] {
			n++
		}
	}
	return n
}

// Publish sends an event to every client subscribed to its topic, or to a
// parent topic (subscribers of "jobs" receive "job:42").
func (h *Hub) Publish(e Event) {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	parent := ""
	if i := strings.IndexByte(e.Topic, ':'); i > 0 {
		parent = e.Topic[:i] + "s"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.topics[e.Topic] || (parent != "" && c.topics[parent]) {
			select {
			case c.send <- e:
			default:
				// Slow client: drop the event rather than block publishers.
			}
		}
	}
}

type clientMsg struct {
	Op     string   `json:"op"` // subscribe | unsubscribe
	Topics []string `json:"topics"`
}

// Serve upgrades the request and runs the client until it disconnects.
// originPatterns restricts cross-origin upgrades (same-origin is always allowed).
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, authz Authorizer) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		return
	}
	conn.SetReadLimit(64 * 1024)
	c := &client{conn: conn, send: make(chan Event, 256), topics: map[string]bool{}, authz: authz}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()

	ctx, cancel := context.WithCancel(r.Context())
	defer func() {
		cancel()
		h.removeClient(c)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	go h.writeLoop(ctx, c)

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m clientMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		for _, t := range m.Topics {
			switch m.Op {
			case "subscribe":
				if !c.authz(t) {
					c.trySend(Event{Topic: t, Type: "error", Data: "forbidden"})
					continue
				}
				h.subscribe(c, t)
				c.trySend(Event{Topic: t, Type: "subscribed"})
			case "unsubscribe":
				h.unsubscribe(c, t)
			}
		}
	}
}

func (c *client) trySend(e Event) {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	select {
	case c.send <- e:
	default:
	}
}

func (h *Hub) writeLoop(ctx context.Context, c *client) {
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.send:
			b, err := json.Marshal(e)
			if err != nil {
				continue
			}
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = c.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (h *Hub) subscribe(c *client, topic string) {
	h.mu.Lock()
	if c.topics[topic] {
		h.mu.Unlock()
		return
	}
	c.topics[topic] = true
	starter := h.starter
	for p, s := range h.byPrefix {
		if strings.HasPrefix(topic, p) {
			starter = s
		}
	}
	st, running := h.streams[topic]
	if running {
		st.refs++
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	if starter == nil {
		return
	}
	stop, err := starter(context.Background(), topic, h.Publish)
	if err != nil {
		h.log.Warn("ws stream start failed", "topic", topic, "err", err)
		c.trySend(Event{Topic: topic, Type: "error", Data: err.Error()})
		return
	}
	if stop == nil {
		return
	}
	h.mu.Lock()
	if existing, ok := h.streams[topic]; ok {
		existing.refs++
		h.mu.Unlock()
		stop()
		return
	}
	h.streams[topic] = &stream{stop: stop, refs: 1}
	h.mu.Unlock()
}

func (h *Hub) unsubscribe(c *client, topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !c.topics[topic] {
		return
	}
	delete(c.topics, topic)
	h.release(topic)
}

// release must be called with h.mu held.
func (h *Hub) release(topic string) {
	if st, ok := h.streams[topic]; ok {
		st.refs--
		if st.refs <= 0 {
			delete(h.streams, topic)
			go st.stop()
		}
	}
}

func (h *Hub) removeClient(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
	for t := range c.topics {
		h.release(t)
	}
}
