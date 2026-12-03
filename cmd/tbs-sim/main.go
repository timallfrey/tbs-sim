// Command tbs-sim runs the bench simulator: the sim PLC against the process
// sim, optionally driven by a scenario, with a log view of everything that
// changes. Bench only; never a production controller.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/bench"
	"github.com/timallfrey/tbs-sim/internal/sim/gcserver"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
	"github.com/timallfrey/tbs-sim/internal/sim/tagserver"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tbs-sim:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		scenarioPath = flag.String("scenario", "", "scenario YAML (its config is used unless -config is given)")
		configPath   = flag.String("config", "", "site config YAML")
		speed        = flag.Float64("speed", 60, "sim speed × real time (1–600); 0 = as fast as possible")
		duration     = flag.Duration("duration", 0, "sim time to run (default: the scenario's duration; forever without one)")
		status       = flag.Duration("status", 10*time.Minute, "sim time between status summaries; 0 = off")
		cold         = flag.Bool("cold", false, "cold start: run the restart sequence before sampling")
		defaults     = flag.Bool("defaults", false, "start the PLC on safe default timings (retained values lost, topology kept)")
		blank        = flag.Bool("blank", false, "start the PLC with no retained parameters, as after a PLC swap: unconfigured until the app pushes")
		listen       = flag.String("listen", ":8091", "tag server address for the app (PoC tag protocol at /tags, bench GC at /gc); empty = off")
		fakeApp      = flag.String("fake-app", "auto", "keep the app heartbeat alive without an app: on, off, or auto (on only when -listen is empty)")
		verbose      = flag.Bool("v", false, "also log every point selection")
		startAt      = flag.String("start", "", "sim clock start, RFC 3339 (default: now)")
	)
	flag.Parse()

	var scen *scenario.Scenario
	if *scenarioPath != "" {
		s, err := scenario.Load(*scenarioPath)
		if err != nil {
			return err
		}
		scen = s
		if *configPath == "" {
			*configPath = s.ConfigPath()
		}
		if *duration == 0 {
			*duration = s.Duration.D()
		}
	}
	if *configPath == "" {
		return errors.New("need -config or a -scenario that names one")
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	start := time.Time{}
	if *startAt != "" {
		if start, err = time.Parse(time.RFC3339, *startAt); err != nil {
			return fmt.Errorf("-start: %w", err)
		}
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{} // sim time is in "t"
			}
			return a
		},
	}))

	fake := *fakeApp == "on" || (*fakeApp == "auto" && *listen == "")
	if *fakeApp != "on" && *fakeApp != "off" && *fakeApp != "auto" {
		return fmt.Errorf("-fake-app %q: want on, off or auto", *fakeApp)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The bench controller owns the running sim. With a tag server (an app
	// connected), the HMI's Bench page can start another run, pause it or
	// change its speed (PoC, PLAN.md §20), and a run pauses at its end
	// instead of exiting. Without one, the sim exits at the end as before.
	var ts *tagserver.Server
	var cur atomic.Pointer[sim.Sim]
	ctl := bench.New(ctx, bench.Options{
		Config: cfg, ConfigPath: *configPath, Scenarios: bench.ScenarioDir(*scenarioPath), FakeApp: fake,
		WallWatchdog: *listen != "", StatusEvery: *status, Log: log,
		OnEvent: func(e sim.Event) {
			attrs := []any{"t", clock(e.Elapsed), "kind", e.Kind}
			if e.Bank != "" {
				attrs = append(attrs, "bank", e.Bank)
			}
			log.Log(context.Background(), e.Level, e.Msg, attrs...)
		},
		OnComms: func(up bool) {
			if ts != nil {
				ts.SetAvailable(up)
			}
		},
		OnSim: func(s *sim.Sim) {
			cur.Store(s)
			if ts != nil {
				ts.SetPLC(s.PLC())
				ts.SetAvailable(true) // a new run starts with the link up
			}
		},
		OnEnd: func() {
			if *listen == "" {
				stop()
			}
		},
	})

	serve := func() {}
	if *listen != "" {
		ts = tagserver.New(nil, log)
		mux := http.NewServeMux()
		mux.Handle("/tags", ts)
		mux.Handle("/gc", gcserver.Handler(func() gcserver.GC { return cur.Load().Plant().GC() }))
		mux.Handle("/bench", ctl.Handler())
		mux.Handle("/bench/", ctl.Handler())
		srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return fmt.Errorf("tag server: %w", err)
		}
		serve = func() { go srv.Serve(ln) } // once the first run exists
		defer func() {
			ts.Close()
			srv.Close()
		}()
		log.Info("tag server listening", "addr", ln.Addr().String(), "path", "/tags", "gc", "/gc", "bench", "/bench", "fake_app", fake)
	}

	name := ""
	if scen != nil {
		name = strings.TrimSuffix(filepath.Base(*scenarioPath), filepath.Ext(*scenarioPath))
	}
	req := bench.Request{Scenario: name, Speed: *speed}
	if *duration > 0 {
		req.Duration = duration.String()
	}
	st, err := ctl.Start(req, &sim.Options{Cold: *cold, Defaults: *defaults, Blank: *blank, Start: start})
	if err != nil {
		return err
	}
	serve()
	log.Info("starting", "t", clock(0), "site", cfg.Site.Name, "scenario", st.Scenario, "fake_app", fake,
		"speed", *speed, "duration", *duration, "start", st.Begin.Format(time.RFC3339))
	<-ctx.Done()
	ctl.Pause()
	log.Info("stopped", "t", clock(time.Duration(ctl.Status().ElapsedS*float64(time.Second))))
	return nil
}

// clock formats sim elapsed time as h:mm:ss.
func clock(d time.Duration) string {
	d = d.Truncate(time.Second)
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}
