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
	"strings"
	"syscall"
	"time"

	"github.com/timallfrey/tbs-sim/internal/api"
	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "useradd" || os.Args[1] == "passwd") {
		f := userAdd
		if os.Args[1] == "passwd" {
			f = passwd
		}
		if err := f(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "tbs-server %s: %v\n", os.Args[1], err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tbs-server:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		bootPath   = flag.String("bootstrap", "", "signed config package to install if none is active yet (first start); make pack builds one")
		trustDir   = flag.String("trust", "keys", "directory of trusted package signing keys (*.pub)")
		configPath = flag.String("config", "", "removed: engineering config comes only from signed packages (use -bootstrap)")
		plcURL     = flag.String("plc", "ws://localhost:8091/tags", "PLC: tbs-sim tag server URL")
		listen     = flag.String("listen", ":8090", "HTTP listen address (API under /api, live feed at /ws/live)")
		dsn        = flag.String("db", os.Getenv("DATABASE_URL"), `historian DSN (default $DATABASE_URL); "memory" = in-memory, nothing kept`)
		autoPush   = flag.Bool("auto-push", true, "push the master config's parameters when the PLC's differ")
		tubeEvery  = flag.Duration("tube-sample", time.Minute, "PLC time between tube flow/vacuum samples; 0 = off")
		webDir     = flag.String("web", "web/dist", "built HMI to serve at / (empty = API only; use the Vite dev server instead)")
		upsShut    = flag.Duration("ups-shutdown", 30*time.Second, "shut down cleanly after the UPS reports a low battery for this long; 0 = never")
		publicView = flag.Bool("public-view", true, "let anyone view without logging in (operating always needs a login)")
		verbose    = flag.Bool("v", false, "debug logging")
	)
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	if *configPath != "" {
		return errors.New("-config is gone: engineering config comes only from signed packages (PLAN.md §15). Build one with tbs-eng pack (or make pack) and start with -bootstrap PACKAGE")
	}
	trust, err := cfgpkg.LoadTrust(*trustDir)
	if err != nil {
		return err
	}
	if len(trust) == 0 {
		log.Warn("no trusted signing keys: no config package can be installed", "dir", *trustDir)
	}
	var boot []byte
	if *bootPath != "" {
		if boot, err = os.ReadFile(*bootPath); err != nil {
			return err
		}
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
	if err := bootstrapAdmin(ctx, store, log); err != nil {
		return err
	}
	// The active package is re-verified and re-validated at every start
	// (signature, params, P&ID check, program version).
	cfg, active, err := app.LoadActive(ctx, store, trust, boot, log, time.Now().UTC())
	if err != nil {
		return err
	}

	tube := *tubeEvery
	if tube == 0 {
		tube = -1
	}
	hub := live.NewHub()
	svc, err := app.New(app.Options{
		Config: cfg, Active: active, Trust: trust, PLC: plcclient.NewSim(*plcURL, log), Store: store, Hub: hub, Log: log,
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

	apiSrv := api.New(svc, hub, log).WithPublicView(*publicView)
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
	log.Info("tbs-server", "site", cfg.Site.Name, "config_version", cfg.Version, "package", active.ID, "design", active.Design, "plc", *plcURL, "listen", *listen, "auto_push", *autoPush)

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

// bootstrapAdmin creates an "admin" user if there are no users at all: the
// password comes from $TBS_ADMIN_PASSWORD, or is generated and logged once.
func bootstrapAdmin(ctx context.Context, store historian.Store, log *slog.Logger) error {
	n, err := store.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	pw, generated := os.Getenv("TBS_ADMIN_PASSWORD"), false
	if pw == "" {
		pw, generated = auth.RandomPassword(), true
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		return fmt.Errorf("TBS_ADMIN_PASSWORD: %w", err)
	}
	if err := store.CreateUser(ctx, &historian.User{Username: "admin", DisplayName: "Administrator", PasswordHash: h, Roles: []string{auth.RoleAdmin}}); err != nil {
		return err
	}
	if generated {
		log.Warn("no users: created user \"admin\" with a generated password (change it, or set TBS_ADMIN_PASSWORD next time)", "password", pw)
		line := strings.Repeat("=", 72)
		fmt.Fprintf(os.Stderr, "\n%s\n  First start: created user \"admin\" with password:  %s\n\n"+
			"  It is shown only this once. To change it later:\n"+
			"    TBS_NEW_PASSWORD='...' tbs-server passwd -username admin -db '<DSN>'\n%s\n\n", line, pw, line)
	} else {
		log.Info("no users: created user \"admin\" from TBS_ADMIN_PASSWORD")
	}
	return nil
}

// userAdd: tbs-server useradd -username tim -name "Tim" -roles operate [-db DSN]
// The password comes from $TBS_NEW_PASSWORD (kept out of shell history).
func userAdd(args []string) error {
	fs := flag.NewFlagSet("useradd", flag.ContinueOnError)
	dsn := fs.String("db", os.Getenv("DATABASE_URL"), "historian DSN (default $DATABASE_URL)")
	username := fs.String("username", "", "login name")
	name := fs.String("name", "", "display name (default: the username)")
	roles := fs.String("roles", auth.RoleView, "comma-separated: "+strings.Join(auth.AllRoles, ", "))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" || *dsn == "" {
		return errors.New("need -username and -db (or $DATABASE_URL)")
	}
	rs, err := auth.ParseRoles(*roles)
	if err != nil {
		return err
	}
	pw := os.Getenv("TBS_NEW_PASSWORD")
	if pw == "" {
		return errors.New("set the password in $TBS_NEW_PASSWORD")
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if *name == "" {
		*name = *username
	}
	ctx := context.Background()
	pg, err := historian.OpenPostgres(ctx, *dsn, "")
	if err != nil {
		return err
	}
	defer pg.Close()
	u := &historian.User{Username: *username, DisplayName: *name, PasswordHash: h, Roles: rs}
	if err := pg.CreateUser(ctx, u); err != nil {
		return err
	}
	fmt.Printf("created user %s (id %d) with roles %v\n", u.Username, u.ID, rs)
	return nil
}

// passwd: tbs-server passwd -username admin [-db DSN]
// Sets a user's password from $TBS_NEW_PASSWORD and ends their sessions.
// For a lost password; works with the server running.
func passwd(args []string) error {
	fs := flag.NewFlagSet("passwd", flag.ContinueOnError)
	dsn := fs.String("db", os.Getenv("DATABASE_URL"), "historian DSN (default $DATABASE_URL)")
	username := fs.String("username", "", "login name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" || *dsn == "" {
		return errors.New("need -username and -db (or $DATABASE_URL)")
	}
	pw := os.Getenv("TBS_NEW_PASSWORD")
	if pw == "" {
		return errors.New("set the new password in $TBS_NEW_PASSWORD")
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pg, err := historian.OpenPostgres(ctx, *dsn, "")
	if err != nil {
		return err
	}
	defer pg.Close()
	u, err := pg.UserByName(ctx, *username)
	if err != nil {
		return fmt.Errorf("user %q: %w", *username, err)
	}
	if err := pg.SetPassword(ctx, u.ID, h); err != nil {
		return err
	}
	if err := pg.InsertAudit(ctx, &historian.AuditEntry{Time: time.Now().UTC(), Username: "system", Action: "password reset",
		Target: u.Username, Result: "done", Reason: "tbs-server passwd"}); err != nil {
		return err
	}
	fmt.Printf("password changed for %s; their sessions were ended\n", u.Username)
	return nil
}
