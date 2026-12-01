// Command tbs-server is the supervisory app backend: it follows the PLC,
// records to the historian, keeps the PLC's parameters in step with the
// master config, and serves the HMI's API and live feed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/timallfrey/tbs-sim/internal/api"
	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tbs-server:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		configPath = flag.String("config", "configs/2x20.yaml", "master site config")
		plcURL     = flag.String("plc", "ws://localhost:8091/tags", "PLC: tbs-sim tag server URL")
		listen     = flag.String("listen", ":8090", "HTTP listen address (API under /api, live feed at /ws/live)")
		dsn        = flag.String("db", os.Getenv("DATABASE_URL"), `historian DSN (default $DATABASE_URL); "memory" = in-memory, nothing kept`)
		autoPush   = flag.Bool("auto-push", true, "push the master config's parameters when the PLC's differ")
		tubeEvery  = flag.Duration("tube-sample", time.Minute, "PLC time between tube flow/vacuum samples; 0 = off")
		webDir     = flag.String("web", "web/dist", "built HMI to serve at / (empty = API only; use the Vite dev server instead)")
		upsShut    = flag.Duration("ups-shutdown", 30*time.Second, "shut down cleanly after the UPS reports a low battery for this long; 0 = never")
		verbose    = flag.Bool("v", false, "debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var store historian.Store
	switch *dsn {
	case "":
		return errors.New(`no historian: set DATABASE_URL or -db (use -db memory to run without one)`)
	case "memory":
		log.Warn("in-memory historian: nothing is kept after exit")
		store = historian.NewMemory()
	default:
		pg, err := historian.OpenPostgres(ctx, *dsn, "")
		if err != nil {
			return err
		}
		store = pg
	}
	defer store.Close()

	tube := *tubeEvery
	if tube == 0 {
		tube = -1
	}
	hub := live.NewHub()
	svc, err := app.New(app.Options{
		Config: cfg, PLC: plcclient.NewSim(*plcURL, log), Store: store, Hub: hub, Log: log,
		AutoPush: *autoPush, TubeSampleInterval: tube,
		ShutdownOnLowBattery: *upsShut,
		OnShutdown: func(reason string) {
			log.Warn("shutting down", "reason", reason)
			stop()
		},
	})
	if err != nil {
		return err
	}

	apiSrv := api.New(svc, hub, log)
	if *webDir != "" {
		if st, err := os.Stat(filepath.Join(*webDir, "index.html")); err == nil && !st.IsDir() {
			apiSrv.WithWeb(*webDir)
			log.Info("serving HMI", "dir", *webDir)
		} else {
			log.Info("no built HMI; API only (make web-build, or make web for the dev server)", "dir", *webDir)
		}
	}
	srv := &http.Server{Addr: *listen, Handler: apiSrv.Handler(), ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	log.Info("tbs-server", "site", cfg.Site.Name, "config_version", cfg.Version, "plc", *plcURL, "listen", *listen, "auto_push", *autoPush)

	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	select {
	case err := <-errc:
		stop()
		<-done
		return fmt.Errorf("http: %w", err)
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shut)
	return <-done
}
