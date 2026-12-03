// Package tagserver exposes the sim PLC's tags over the PoC tag protocol
// (PLAN.md §6.4): JSON over WebSocket, read/subscribe/write by tag path.
//
// Requests (client → server), each with a client-chosen id:
//
//	{"id":1,"op":"read","paths":["TBS_System","TBS_Bank[0].State"]}
//	{"id":2,"op":"subscribe","paths":["TBS_System","TBS_Bank"],"interval_ms":50}
//	{"id":3,"op":"write","path":"TBS_Cmd","value":{...}}
//
// Responses (server → client):
//
//	{"id":1,"op":"result","values":{"TBS_System":{...},"TBS_Bank[0].State":3}}
//	{"id":3,"op":"result"}
//	{"id":2,"op":"update","values":{...}}   // subscribed paths that changed
//	{"id":n,"op":"error","error":"..."}
//
// A subscription sends every path once, then only paths whose value changed,
// checked every interval of real time. Only whole app-writable tags
// (contract.AppWritable) can be written, so a command is always written in
// one piece.
package tagserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// PLC is what the tag server needs from the sim PLC.
type PLC interface {
	Snapshot() contract.Tags
	WriteCmd(contract.Cmd)
	WriteAppHeartbeat(int32)
	WriteParamStage(contract.Params)
}

// Request is a client message.
type Request struct {
	ID         int64           `json:"id"`
	Op         string          `json:"op"`
	Paths      []string        `json:"paths,omitempty"`
	Path       string          `json:"path,omitempty"`
	Value      json.RawMessage `json:"value,omitempty"`
	IntervalMs int             `json:"interval_ms,omitempty"`
}

// Response is a server message.
type Response struct {
	ID     int64                      `json:"id"`
	Op     string                     `json:"op"`
	Values map[string]json.RawMessage `json:"values,omitempty"`
	Error  string                     `json:"error,omitempty"`
}

const (
	DefaultInterval = 50 * time.Millisecond
	MinInterval     = 10 * time.Millisecond
)

// Server serves the tag protocol for one PLC.
type Server struct {
	plc PLC
	log *slog.Logger
	up  websocket.Upgrader

	mu      sync.Mutex
	clients map[*websocket.Conn]bool
	down    bool
}

// SetAvailable takes the server down (dropping clients and refusing new
// ones, as if the network link failed) or brings it back.
func (s *Server) SetAvailable(up bool) {
	s.mu.Lock()
	s.down = !up
	s.mu.Unlock()
	if !up {
		s.Close()
	}
}

// SetPLC points the server at another PLC (a new bench run): clients stay
// connected and see the new PLC's tags from their next read.
func (s *Server) SetPLC(p PLC) {
	s.mu.Lock()
	s.plc = p
	s.mu.Unlock()
}

func (s *Server) cur() PLC {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plc
}

// Close disconnects every client.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		c.Close()
	}
}

// New returns a tag server.
func New(plc PLC, log *slog.Logger) *Server {
	return &Server{plc: plc, log: log, clients: map[*websocket.Conn]bool{}, up: websocket.Upgrader{
		// Bench tool on a local network; the app connects server-to-server.
		CheckOrigin: func(*http.Request) bool { return true },
	}}
}

// ServeHTTP upgrades to a WebSocket and serves the protocol until the
// client goes away.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	down := s.down
	s.mu.Unlock()
	if down {
		http.Error(w, "link down", http.StatusServiceUnavailable)
		return
	}
	conn, err := s.up.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade has replied
	}
	s.log.Info("tag client connected", "remote", r.RemoteAddr)
	s.mu.Lock()
	s.clients[conn] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, conn)
		s.mu.Unlock()
	}()
	c := &client{srv: s, conn: conn, out: make(chan Response, 64)}
	ctx, cancel := context.WithCancel(r.Context())
	go c.writeLoop(ctx, cancel)
	c.readLoop(ctx) // returns when the socket closes or fails
	cancel()
	c.subs.Wait()
	s.log.Info("tag client disconnected", "remote", r.RemoteAddr)
}

type client struct {
	srv  *Server
	conn *websocket.Conn
	out  chan Response
	subs sync.WaitGroup
}

func (c *client) send(ctx context.Context, r Response) {
	select {
	case c.out <- r:
	case <-ctx.Done():
	}
}

// writeLoop owns writes. On exit it closes the socket, which ends readLoop.
func (c *client) writeLoop(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()
	defer c.conn.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := c.conn.WriteJSON(r); err != nil {
				return
			}
		}
	}
}

func (c *client) readLoop(ctx context.Context) {
	for {
		var req Request
		if err := c.conn.ReadJSON(&req); err != nil {
			return
		}
		switch req.Op {
		case "read":
			vals, err := readPaths(c.srv.cur().Snapshot(), req.Paths)
			c.reply(ctx, req.ID, vals, err)
		case "write":
			c.reply(ctx, req.ID, nil, c.srv.write(req.Path, req.Value))
		case "subscribe":
			if _, err := readPaths(c.srv.cur().Snapshot(), req.Paths); err != nil {
				c.reply(ctx, req.ID, nil, err)
				continue
			}
			iv := time.Duration(req.IntervalMs) * time.Millisecond
			if iv == 0 {
				iv = DefaultInterval
			}
			iv = max(iv, MinInterval)
			c.subs.Add(1)
			go c.subscription(ctx, req.ID, req.Paths, iv)
		default:
			c.reply(ctx, req.ID, nil, fmt.Errorf("unknown op %q", req.Op))
		}
	}
}

func (c *client) reply(ctx context.Context, id int64, vals map[string]json.RawMessage, err error) {
	r := Response{ID: id, Op: "result", Values: vals}
	if err != nil {
		r = Response{ID: id, Op: "error", Error: err.Error()}
	}
	c.send(ctx, r)
}

func (c *client) subscription(ctx context.Context, id int64, paths []string, iv time.Duration) {
	defer c.subs.Done()
	last := map[string]string{}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		vals, err := readPaths(c.srv.cur().Snapshot(), paths)
		if err != nil {
			c.send(ctx, Response{ID: id, Op: "error", Error: err.Error()})
			return
		}
		changed := map[string]json.RawMessage{}
		for p, v := range vals {
			if last[p] != string(v) {
				changed[p] = v
				last[p] = string(v)
			}
		}
		if len(changed) > 0 {
			c.send(ctx, Response{ID: id, Op: "update", Values: changed})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) write(path string, raw json.RawMessage) error {
	if !contract.AppWritable[path] {
		return fmt.Errorf("%s is not app-writable (writable: %s, %s, %s)", path,
			contract.TagCmd, contract.TagAppHeartbeat, contract.TagParamStage)
	}
	strict := func(v any) error {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	switch path {
	case contract.TagCmd:
		var c contract.Cmd
		if err := strict(&c); err != nil {
			return err
		}
		s.cur().WriteCmd(c)
	case contract.TagAppHeartbeat:
		var v int32
		if err := strict(&v); err != nil {
			return err
		}
		s.cur().WriteAppHeartbeat(v)
	case contract.TagParamStage:
		var p contract.Params
		if err := strict(&p); err != nil {
			return err
		}
		s.cur().WriteParamStage(p)
	}
	return nil
}

// readPaths resolves each path against a snapshot and JSON-encodes it.
func readPaths(t contract.Tags, paths []string) (map[string]json.RawMessage, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("no paths")
	}
	out := make(map[string]json.RawMessage, len(paths))
	root := reflect.ValueOf(t)
	for _, p := range paths {
		v, err := Resolve(root, p)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v.Interface())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out[p] = b
	}
	return out, nil
}

// Resolve walks a tag path such as "TBS_Bank[1].Result.Avg[0].CH4Pct"
// from a contract.Tags value.
func Resolve(root reflect.Value, path string) (reflect.Value, error) {
	parts := strings.Split(path, ".")
	name, idx, err := splitIndex(parts[0])
	if err != nil {
		return reflect.Value{}, fmt.Errorf("%s: %w", path, err)
	}
	field, ok := contract.TagNames[name]
	if !ok {
		return reflect.Value{}, fmt.Errorf("%s: unknown tag %q", path, name)
	}
	v := root.FieldByName(field)
	if v, err = index(v, idx); err != nil {
		return reflect.Value{}, fmt.Errorf("%s: %w", path, err)
	}
	for _, part := range parts[1:] {
		name, idx, err := splitIndex(part)
		if err != nil {
			return reflect.Value{}, fmt.Errorf("%s: %w", path, err)
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, fmt.Errorf("%s: %q has no members", path, name)
		}
		f := v.FieldByName(name)
		if !f.IsValid() {
			return reflect.Value{}, fmt.Errorf("%s: no member %q", path, name)
		}
		if v, err = index(f, idx); err != nil {
			return reflect.Value{}, fmt.Errorf("%s: %w", path, err)
		}
	}
	return v, nil
}

// splitIndex splits "Bank[3]" into "Bank", 3; "Bank" gives -1.
func splitIndex(s string) (string, int, error) {
	i := strings.IndexByte(s, '[')
	if i < 0 {
		return s, -1, nil
	}
	if !strings.HasSuffix(s, "]") {
		return "", 0, fmt.Errorf("bad index in %q", s)
	}
	n, err := strconv.Atoi(s[i+1 : len(s)-1])
	if err != nil || n < 0 {
		return "", 0, fmt.Errorf("bad index in %q", s)
	}
	return s[:i], n, nil
}

func index(v reflect.Value, i int) (reflect.Value, error) {
	if i < 0 {
		return v, nil
	}
	if v.Kind() != reflect.Array {
		return reflect.Value{}, fmt.Errorf("not an array")
	}
	if i >= v.Len() {
		return reflect.Value{}, fmt.Errorf("index %d out of range [0, %d)", i, v.Len())
	}
	return v.Index(i), nil
}
