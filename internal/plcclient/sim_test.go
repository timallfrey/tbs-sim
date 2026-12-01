package plcclient

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// startSim runs the bench sim at 50× behind a tag server and returns its URL.
func startSim(t *testing.T, ctx context.Context) (string, *sim.Sim, *tagserver.Server) {
	t.Helper()
	cfg, err := config.Load(filepath.Join("..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := sim.New(sim.Options{Config: cfg, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	ts := tagserver.New(s.PLC(), quiet)
	srv := httptest.NewServer(ts)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)
	go s.Run(ctx, 50, 0)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), s, ts
}

func next(t *testing.T, c Client, cond func(Update) bool) Update {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case u := <-c.Updates():
			if cond(u) {
				return u
			}
		case <-deadline:
			t.Fatal("timed out waiting for update")
		}
	}
}

func TestSimClientRoundTrip(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	url, s, srv := startSim(t, ctx)

	c := NewSim(url, quiet)
	go c.Run(ctx)

	// Wait for data from a scanning PLC (the client may connect before the first scan).
	u := next(t, c, func(u Update) bool { return u.Connected && u.Tags.System.Heartbeat > 0 })
	if !u.Tags.Bank[0].Enabled || !u.Tags.Bank[1].Enabled || u.Tags.Bank[2].Enabled {
		t.Errorf("banks fitted %v %v %v, want 2", u.Tags.Bank[0].Enabled, u.Tags.Bank[1].Enabled, u.Tags.Bank[2].Enabled)
	}
	if u.Tags.ParamActive.ConfigVersion != 1 {
		t.Errorf("ParamActive version %d, want 1", u.Tags.ParamActive.ConfigVersion)
	}
	hb := u.Tags.System.Heartbeat
	next(t, c, func(u Update) bool { return u.Tags.System.Heartbeat > hb })

	// Writes reach the PLC.
	if err := c.WriteAppHeartbeat(ctx, 77); err != nil {
		t.Fatal(err)
	}
	if got := s.PLC().Snapshot().AppHeartbeat; got != 77 {
		t.Errorf("PLC AppHeartbeat %d, want 77", got)
	}
	cmd := contract.Cmd{Seq: 1, Code: int32(contract.CmdHoldPoint), Bank: 1}
	if err := c.WriteCmd(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	next(t, c, func(u Update) bool { return u.Tags.CmdAck.Seq == 1 })

	// Losing the connection reports Connected = false, then it reconnects.
	srv.Close()
	next(t, c, func(u Update) bool { return !u.Connected })
	if err := c.WriteAppHeartbeat(ctx, 78); err == nil {
		t.Error("write succeeded while disconnected")
	}
	next(t, c, func(u Update) bool { return u.Connected })
}
