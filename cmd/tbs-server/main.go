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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/timallfrey/tbs-sim/internal/api"
	"github.com/timallfrey/tbs-sim/internal/app"
	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/cfgpkg"
	"github.com/timallfrey/tbs-sim/internal/gcclient"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/notify"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "useradd" || os.Args[1] == "pin" || os.Args[1] == "passwd") {
		f := userAdd
		if os.Args[1] != "useradd" {
			f = resetPIN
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
		idle       = flag.Duration("idle-timeout", 15*time.Minute, "inactivity before a station goes back to view-only")
		localSt    = flag.Bool("local-station", true, "treat this machine (loopback) as an approved control station; turn off behind a reverse proxy")
		publicURL  = flag.String("public-url", "http://localhost:8090", "this server's URL as phones and mail clients reach it (for respond links in notifications)")
		smtpAddr   = flag.String("smtp", "", "SMTP relay host:port for email notifications (empty = bench outbox)")
		smtpFrom   = flag.String("smtp-from", "tbs@localhost", "From address for email notifications")
		smsURL     = flag.String("sms-gateway", "", "SMS gateway URL (POST {to, text}); empty = bench outbox")
		gcURL      = flag.String("gc", "http://localhost:8091/gc", "direct-sampling GC's results endpoint (tbs-sim's bench GC); empty = none")
		benchURL   = flag.String("bench", "http://localhost:8091/bench", "tbs-sim's bench control, for the HMI's Bench page (PoC only); empty = no page")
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
	// Notifications (PLAN.md §19): webhooks always; email and SMS through a
	// relay/gateway when configured, else the bench outbox (nothing leaves).
	outbox := &notify.Outbox{}
	senders := map[string]notify.Sender{notify.ChannelWebhook: notify.Webhook{}, notify.ChannelEmail: outbox, notify.ChannelSMS: outbox}
	if *smtpAddr != "" {
		senders[notify.ChannelEmail] = notify.Email{Addr: *smtpAddr, From: *smtpFrom}
	}
	if *smsURL != "" {
		senders[notify.ChannelSMS] = notify.SMSGateway{URL: *smsURL}
	}
	var gc app.GCSource
	if *gcURL != "" {
		gc = &gcclient.Client{URL: *gcURL}
	}
	var svc *app.Service
	notifier := notify.New(cfg.Site.Name, *publicURL, senders, func(r notify.Result) {
		if svc != nil {
			svc.Notified(r)
		}
	})
	svc, err = app.New(app.Options{
		Notify: notifier, GC: gc,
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

	apiSrv := api.New(svc, hub, log).WithAccess(*idle, *localSt).WithOutbox(outbox).WithBench(*benchURL)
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

// bootstrapAdmin creates the first account if there are none at all: an
// Engineer called "admin" (the bench's way in; create named accounts from
// the HMI, then disable it). Its PIN comes from $TBS_ADMIN_PIN (which, on the
// bench, also resets an existing admin to that PIN on every start), or a
// one-time PIN is generated, shown once, and must be changed at sign-on.
func bootstrapAdmin(ctx context.Context, store historian.Store, log *slog.Logger) error {
	pin := os.Getenv("TBS_ADMIN_PIN")
	if pin == "" {
		pin = os.Getenv("TBS_ADMIN_PASSWORD") // M5 name
	}
	if pin != "" {
		// Bench convenience (PoC): with TBS_ADMIN_PIN set, "admin" always
		// exists, is enabled, is an Engineer and has that PIN, whatever the
		// database already holds. make server sets it. A site would not.
		if u, err := store.UserByName(ctx, "admin"); err == nil {
			if err := auth.CheckPIN(u, pin); err != nil || u.MustChangePIN {
				h, err := auth.HashPIN(pin)
				if err != nil {
					return fmt.Errorf("TBS_ADMIN_PIN: %w", err)
				}
				if err := store.SetPIN(ctx, u.ID, h, false); err != nil {
					return err
				}
			}
			if u.Disabled || !slices.Contains(u.Roles, auth.RoleEngineer) {
				u.Disabled = false
				if !slices.Contains(u.Roles, auth.RoleEngineer) {
					u.Roles = append(u.Roles, auth.RoleEngineer)
				}
				if err := store.UpdateUser(ctx, u); err != nil {
					return err
				}
			}
			log.Info("TBS_ADMIN_PIN: user \"admin\" (engineer) signs on with it")
			return nil
		}
	}
	n, err := store.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	generated := pin == ""
	if generated {
		pin = auth.RandomPIN()
	}
	h, err := auth.HashPIN(pin)
	if err != nil {
		return fmt.Errorf("TBS_ADMIN_PIN: %w", err)
	}
	if err := store.CreateUser(ctx, &historian.User{Username: "admin", DisplayName: "Bootstrap admin", PasswordHash: h,
		Roles: []string{auth.RoleEngineer}, MustChangePIN: generated}); err != nil {
		return err
	}
	if generated {
		log.Warn("no users: created \"admin\" (engineer) with a one-time PIN; it must be changed at first sign-on", "pin", pin)
		line := strings.Repeat("=", 72)
		fmt.Fprintf(os.Stderr, "\n%s\n  First start: created user \"admin\" with the one-time PIN:  %s\n\n"+
			"  It is shown only this once, and must be changed at first sign-on.\n"+
			"  Then create named accounts (Users tab) and disable this one.\n%s\n\n", line, pin, line)
	} else {
		log.Info("no users: created \"admin\" (engineer) from TBS_ADMIN_PIN")
	}
	return nil
}

// userAdd: tbs-server useradd -username jo -name "Jo Smith" -roles technician [-db DSN]
// The PIN comes from $TBS_NEW_PIN; without it, a one-time PIN is printed
// and must be changed at first sign-on.
func userAdd(args []string) error {
	fs := flag.NewFlagSet("useradd", flag.ContinueOnError)
	dsn := fs.String("db", os.Getenv("DATABASE_URL"), "historian DSN (default $DATABASE_URL)")
	username := fs.String("username", "", "sign-on name")
	name := fs.String("name", "", "display name (required: accounts are named, never shared)")
	roles := fs.String("roles", auth.RoleOperator, "comma-separated: "+strings.Join(auth.AllRoles, ", "))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" || *name == "" || *dsn == "" {
		return errors.New("need -username, -name and -db (or $DATABASE_URL)")
	}
	rs, err := auth.ParseRoles(*roles)
	if err != nil {
		return err
	}
	pin, oneTime := os.Getenv("TBS_NEW_PIN"), false
	if pin == "" {
		pin, oneTime = auth.RandomPIN(), true
	}
	h, err := auth.HashPIN(pin)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pg, err := historian.OpenPostgres(ctx, *dsn, "")
	if err != nil {
		return err
	}
	defer pg.Close()
	u := &historian.User{Username: *username, DisplayName: *name, PasswordHash: h, Roles: rs, MustChangePIN: oneTime}
	if err := pg.CreateUser(ctx, u); err != nil {
		return err
	}
	pg.InsertAudit(ctx, &historian.AuditEntry{Time: time.Now().UTC(), Username: "system", Action: "user-create", Target: u.Username,
		Result: "created", Reason: "tbs-server useradd; roles " + strings.Join(rs, ", ")})
	fmt.Printf("created user %s (id %d) with roles %v\n", u.Username, u.ID, rs)
	if oneTime {
		fmt.Printf("one-time PIN (shown once; must be changed at first sign-on): %s\n", pin)
	}
	return nil
}

// resetPIN: tbs-server pin -username jo [-db DSN]
// The Norditech one-time reset procedure (PLAN.md §18): run on the server
// itself, it issues a one-time PIN that must be changed at sign-on, ends
// the user's sessions, and is audited. There is no other way back in.
func resetPIN(args []string) error {
	fs := flag.NewFlagSet("pin", flag.ContinueOnError)
	dsn := fs.String("db", os.Getenv("DATABASE_URL"), "historian DSN (default $DATABASE_URL)")
	username := fs.String("username", "", "sign-on name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *username == "" || *dsn == "" {
		return errors.New("need -username and -db (or $DATABASE_URL)")
	}
	pin := auth.RandomPIN()
	h, _ := auth.HashPIN(pin)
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
	if err := pg.SetPIN(ctx, u.ID, h, true); err != nil {
		return err
	}
	if err := pg.InsertAudit(ctx, &historian.AuditEntry{Time: time.Now().UTC(), Username: "system", Action: "pin-reset",
		Target: u.Username, Result: "one-time PIN issued", Reason: "tbs-server pin (server console)"}); err != nil {
		return err
	}
	fmt.Printf("one-time PIN for %s (shown once; must be changed at sign-on): %s\ntheir sessions were ended\n", u.Username, pin)
	return nil
}
