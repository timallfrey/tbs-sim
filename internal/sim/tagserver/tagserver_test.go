package tagserver

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

type fakePLC struct {
	mu   sync.Mutex
	tags contract.Tags
}

func (f *fakePLC) Snapshot() contract.Tags { f.mu.Lock(); defer f.mu.Unlock(); return f.tags }
func (f *fakePLC) WriteCmd(c contract.Cmd) { f.mu.Lock(); f.tags.Cmd = c; f.mu.Unlock() }
func (f *fakePLC) WriteAppHeartbeat(v int32) {
	f.mu.Lock()
	f.tags.AppHeartbeat = v
	f.mu.Unlock()
}
func (f *fakePLC) WriteParamStage(p contract.Params) {
	f.mu.Lock()
	f.tags.ParamStage = p
	f.mu.Unlock()
}

func TestResolve(t *testing.T) {
	var tags contract.Tags
	tags.Bank[1].Result.Avg[0].CH4Pct = 4.5
	tags.System.Heartbeat = 7
	root := reflect.ValueOf(tags)
	tests := []struct {
		path string
		want any
		err  string
	}{
		{"TBS_System.Heartbeat", int32(7), ""},
		{"TBS_Bank[1].Result.Avg[0].CH4Pct", float32(4.5), ""},
		{"TBS_Nope", nil, "unknown tag"},
		{"TBS_Bank[4]", nil, "out of range"},
		{"TBS_Bank[x]", nil, "bad index"},
		{"TBS_System.Nope", nil, "no member"},
		{"TBS_System[0]", nil, "not an array"},
		{"TBS_System.Heartbeat.X", nil, "no members"},
	}
	for _, tc := range tests {
		v, err := Resolve(root, tc.path)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err %v, want %q", tc.path, err, tc.err)
			}
			continue
		}
		if err != nil || v.Interface() != tc.want {
			t.Errorf("%s = %v (%v), want %v", tc.path, v, err, tc.want)
		}
	}
}

func dial(t *testing.T, plc PLC) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(New(plc, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	return conn
}

func roundTrip(t *testing.T, conn *websocket.Conn, req string) Response {
	t.Helper()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(req)); err != nil {
		t.Fatal(err)
	}
	var r Response
	if err := conn.ReadJSON(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReadWrite(t *testing.T) {
	plc := &fakePLC{}
	plc.tags.System.Heartbeat = 42
	conn := dial(t, plc)

	r := roundTrip(t, conn, `{"id":1,"op":"read","paths":["TBS_System.Heartbeat"]}`)
	if r.Op != "result" || string(r.Values["TBS_System.Heartbeat"]) != "42" {
		t.Errorf("read = %+v", r)
	}
	r = roundTrip(t, conn, `{"id":2,"op":"write","path":"TBS_Cmd","value":{"Seq":5,"Code":2,"Bank":1,"Point":3}}`)
	if r.Op != "result" || plc.Snapshot().Cmd != (contract.Cmd{Seq: 5, Code: 2, Bank: 1, Point: 3}) {
		t.Errorf("write cmd: %+v, PLC has %+v", r, plc.Snapshot().Cmd)
	}
	r = roundTrip(t, conn, `{"id":3,"op":"write","path":"TBS_AppHeartbeat","value":9}`)
	if r.Op != "result" || plc.Snapshot().AppHeartbeat != 9 {
		t.Errorf("write heartbeat: %+v", r)
	}
	for _, bad := range []struct{ req, want string }{
		{`{"id":4,"op":"write","path":"TBS_System","value":{}}`, "not app-writable"},
		{`{"id":5,"op":"write","path":"TBS_Cmd.Seq","value":1}`, "not app-writable"},
		{`{"id":6,"op":"write","path":"TBS_Cmd","value":{"Sequence":1}}`, "unknown field"},
		{`{"id":7,"op":"read","paths":["TBS_Bank[9]"]}`, "out of range"},
		{`{"id":8,"op":"frobnicate"}`, "unknown op"},
	} {
		r := roundTrip(t, conn, bad.req)
		if r.Op != "error" || !strings.Contains(r.Error, bad.want) {
			t.Errorf("%s → %+v, want error %q", bad.req, r, bad.want)
		}
	}
}

func TestSubscribeSendsChangesOnly(t *testing.T) {
	plc := &fakePLC{}
	conn := dial(t, plc)
	conn.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"op":"subscribe","paths":["TBS_System.Heartbeat","TBS_Bank[0].State"],"interval_ms":10}`))
	var r Response
	if err := conn.ReadJSON(&r); err != nil || r.Op != "update" || len(r.Values) != 2 {
		t.Fatalf("first update %+v %v, want both paths", r, err)
	}
	plc.mu.Lock()
	plc.tags.System.Heartbeat = 1
	plc.mu.Unlock()
	var r2 Response // fresh: decoding into r would merge its map
	if err := conn.ReadJSON(&r2); err != nil || len(r2.Values) != 1 || string(r2.Values["TBS_System.Heartbeat"]) != "1" {
		t.Fatalf("second update %+v %v, want only the heartbeat", r2, err)
	}
}
