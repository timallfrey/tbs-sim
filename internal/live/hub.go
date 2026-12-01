// Package live is the broadcast hub behind the HMI's WebSocket feed.
//
// Each message is encoded once and offered to every subscriber's buffer. A
// subscriber whose buffer is full is cut off rather than silently skipped,
// so a connected client never misses a reading or event without knowing:
// it reconnects and resyncs from a fresh snapshot plus the REST history.
package live

import (
	"encoding/json"
	"sync"
)

// Message is one feed message: {"type": ..., "data": ...}.
type Message struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Message types.
const (
	TypeHello      = "hello"       // first message: server and site identity
	TypeState      = "state"       // full live state (on connect)
	TypeStatePatch = "state_patch" // changed sections; list sections keyed by id (throttled)
	TypeReading    = "reading"     // a completed read window
	TypeEvent      = "event"       // something happened
	TypeAlarms     = "alarms"      // the full current alarm list, on any change
)

// Hub fans messages out to subscribers.
type Hub struct {
	mu   sync.Mutex
	subs map[*Sub]bool
}

// Sub is one subscriber.
type Sub struct {
	C    chan []byte // encoded messages; closed when cut off or unsubscribed
	once sync.Once
}

func (s *Sub) close() { s.once.Do(func() { close(s.C) }) }

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subs: map[*Sub]bool{}} }

// Subscribe adds a subscriber with the given buffer size.
func (h *Hub) Subscribe(buffer int) *Sub {
	s := &Sub{C: make(chan []byte, buffer)}
	h.mu.Lock()
	h.subs[s] = true
	h.mu.Unlock()
	return s
}

// Unsubscribe removes a subscriber and closes its channel.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
	s.close()
}

// Publish sends m to every subscriber, cutting off any that are full.
func (h *Hub) Publish(m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.C <- b:
		default:
			delete(h.subs, s)
			s.close()
		}
	}
	return nil
}

// Subscribers returns the number of subscribers.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}
