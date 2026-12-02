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
	"syscall"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/sim"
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

	var commsHook func(up bool)
	s, err := sim.New(sim.Options{
		OnComms: func(up bool) {
			if commsHook != nil {
				commsHook(up)
			}
		},
		Config:   cfg,
		Scenario: scen,
		Start:    start,
		Cold:     *cold,
		Defaults: *defaults,
		Blank:    *blank,
		FakeApp:  fake,
		OnEvent: func(e sim.Event) {
			attrs := []any{"t", clock(e.Elapsed), "kind", e.Kind}
			if e.Bank != "" {
				attrs = append(attrs, "bank", e.Bank)
			}
			log.Log(context.Background(), e.Level, e.Msg, attrs...)
		},
	})
	if err != nil {
		return err
	}

	name := "(no scenario)"
	if scen != nil {
		name = scen.Name
	}
	log.Info("starting", "t", clock(0), "site", cfg.Site.Name, "scenario", name, "fake_app", fake,
		"speed", *speed, "duration", *duration, "start", s.Now().Format(time.RFC3339))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *listen != "" {
		// A real app writes its heartbeat in wall time.
		s.PLC().UseWallClockWatchdog(time.Now)
		ts := tagserver.New(s.PLC(), log)
		commsHook = ts.SetAvailable
		mux := http.NewServeMux()
		mux.Handle("/tags", ts)
		mux.Handle("/gc", gcserver.Handler(s.Plant().GC()))
		srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return fmt.Errorf("tag server: %w", err)
		}
		go srv.Serve(ln)
		defer func() {
			ts.Close()
			srv.Close()
		}()
		log.Info("tag server listening", "addr", ln.Addr().String(), "path", "/tags", "gc", "/gc", "fake_app", fake)
	}

	summary := func() {
		for _, line := range s.Summary() {
			log.Info(line, "t", clock(s.Elapsed()), "kind", "status")
		}
	}
	if err := s.Step(); err != nil { // first scan sets the baseline
		return err
	}
	summary()
	for ctx.Err() == nil {
		chunk := *status
		if *duration > 0 {
			left := *duration - s.Elapsed()
			if left <= 0 {
				break
			}
			if chunk <= 0 || chunk > left {
				chunk = left
			}
		}
		if err := s.Run(ctx, *speed, chunk); err != nil {
			return err
		}
		summary()
	}
	log.Info("stopped", "t", clock(s.Elapsed()))
	return nil
}

// clock formats sim elapsed time as h:mm:ss.
func clock(d time.Duration) string {
	d = d.Truncate(time.Second)
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}
