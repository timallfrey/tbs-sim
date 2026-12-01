package plcclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Sim talks to the bench sim's tag server over the PoC tag protocol
// (JSON over WebSocket; see internal/sim/tagserver for the wire format).
type Sim struct {
	url      string
	log      *slog.Logger
	interval time.Duration
	timeout  time.Duration

	updates chan Update
	nextID  atomic.Int64

	mu      sync.Mutex // guards conn, pending, writes to conn
	conn    *websocket.Conn
	pending map[int64]chan wireMsg
}

// NewSim returns a client for the tag server at url (e.g. ws://localhost:8091/tags).
func NewSim(url string, log *slog.Logger) *Sim {
	return &Sim{
		url:      url,
		log:      log,
		interval: 50 * time.Millisecond,
		timeout:  5 * time.Second,
		updates:  make(chan Update, 1),
		pending:  map[int64]chan wireMsg{},
	}
}

type wireMsg struct {
	ID         int64                      `json:"id"`
	Op         string                     `json:"op"`
	Paths      []string                   `json:"paths,omitempty"`
	Path       string                     `json:"path,omitempty"`
	Value      any                        `json:"value,omitempty"`
	IntervalMs int                        `json:"interval_ms,omitempty"`
	Values     map[string]json.RawMessage `json:"values,omitempty"`
	Error      string                     `json:"error,omitempty"`
}

// readTags are the tags the app subscribes to: everything. TBS_Cmd is read
// back so the command handshake can pick up its sequence after a restart.
var readTags = func() []string {
	var names []string
	for n := range contract.TagNames {
		names = append(names, n)
	}
	return names
}()

// WithInterval sets how often the tag server checks for changes (default
// 50 ms). Accelerated sims need it shorter than a read window.
func (s *Sim) WithInterval(d time.Duration) *Sim {
	s.interval = d
	return s
}

func (s *Sim) Updates() <-chan Update { return s.updates }

// Run implements Client.
func (s *Sim) Run(ctx context.Context) error {
	backoff := 500 * time.Millisecond
	var last contract.Tags
	for ctx.Err() == nil {
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, s.url, nil)
		if err != nil {
			s.log.Debug("plc connect failed", "url", s.url, "err", err)
		} else {
			backoff = 500 * time.Millisecond
			s.log.Info("plc connected", "url", s.url)
			last = s.session(ctx, conn, last)
			s.log.Warn("plc connection lost", "url", s.url)
			publish(s.updates, Update{Tags: last, Connected: false, Received: time.Now()})
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 5*time.Second)
	}
	return nil
}

// session serves one connection until it fails. It returns the last tags seen.
func (s *Sim) session(ctx context.Context, conn *websocket.Conn, tags contract.Tags) contract.Tags {
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.conn = nil
		for id, ch := range s.pending {
			close(ch)
			delete(s.pending, id)
		}
		s.mu.Unlock()
		conn.Close()
	}()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	subID := s.nextID.Add(1)
	if err := s.send(wireMsg{ID: subID, Op: "subscribe", Paths: readTags, IntervalMs: int(s.interval / time.Millisecond)}); err != nil {
		return tags
	}
	seen := map[string]bool{}
	connected := false
	for {
		var m wireMsg
		if err := conn.ReadJSON(&m); err != nil {
			return tags
		}
		switch {
		case m.ID == subID && m.Op == "update":
			for path, raw := range m.Values {
				if err := mergeTag(&tags, path, raw); err != nil {
					s.log.Error("bad tag update", "path", path, "err", err)
					return tags
				}
				seen[path] = true
			}
			// Only report connected once every tag has been seen.
			if !connected && len(seen) == len(readTags) {
				connected = true
			}
			if connected {
				publish(s.updates, Update{Tags: tags, Connected: true, Received: time.Now()})
			}
		case m.ID == subID && m.Op == "error":
			s.log.Error("plc subscription failed", "err", m.Error)
			return tags
		default:
			s.mu.Lock()
			ch := s.pending[m.ID]
			delete(s.pending, m.ID)
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
}

func (s *Sim) send(m wireMsg) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return ErrNotConnected
	}
	s.conn.SetWriteDeadline(time.Now().Add(s.timeout))
	return s.conn.WriteJSON(m)
}

func (s *Sim) write(ctx context.Context, path string, v any) error {
	id := s.nextID.Add(1)
	ch := make(chan wireMsg, 1)
	s.mu.Lock()
	if s.conn == nil {
		s.mu.Unlock()
		return ErrNotConnected
	}
	s.pending[id] = ch
	s.mu.Unlock()

	if err := s.send(wireMsg{ID: id, Op: "write", Path: path, Value: v}); err != nil {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return fmt.Errorf("write %s: %w", path, err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	select {
	case m, ok := <-ch:
		switch {
		case !ok:
			return fmt.Errorf("write %s: %w", path, ErrNotConnected)
		case m.Op == "error":
			return fmt.Errorf("write %s: %s", path, m.Error)
		}
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return fmt.Errorf("write %s: %w", path, ctx.Err())
	}
}

func (s *Sim) WriteCmd(ctx context.Context, c contract.Cmd) error {
	return s.write(ctx, contract.TagCmd, c)
}

func (s *Sim) WriteAppHeartbeat(ctx context.Context, v int32) error {
	return s.write(ctx, contract.TagAppHeartbeat, v)
}

func (s *Sim) WriteParamStage(ctx context.Context, p contract.Params) error {
	return s.write(ctx, contract.TagParamStage, p)
}

// mergeTag decodes one top-level tag into tags.
func mergeTag(tags *contract.Tags, path string, raw json.RawMessage) error {
	field, ok := contract.TagNames[path]
	if !ok {
		return fmt.Errorf("unknown tag %q", path)
	}
	dst := reflect.ValueOf(tags).Elem().FieldByName(field).Addr().Interface()
	return json.Unmarshal(raw, dst)
}
