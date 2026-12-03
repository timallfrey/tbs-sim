// Package bench is tbs-sim's bench control (PoC only, PLAN.md §20): it
// owns the running sim and can start another scenario in its place, pause
// it, resume it or change its speed, over a small HTTP API next to the tag
// server. It is a demo convenience: a real PLC has nothing like it, and the
// server uses it only for the HMI's Bench page.
//
//	GET  /bench          {"status": Status, "scenarios": [ScenarioInfo]}
//	POST /bench/run      Request → Status   start a run (replaces the current one)
//	POST /bench/pause    → Status
//	POST /bench/resume   → Status
//	POST /bench/speed    {"speed": 120} → Status
//
// A new run keeps the PLC's active parameters (what the app pushed, the
// topology included), so the bank arrangement survives; the plant, its
// gases and the PLC's runtime state start afresh, at the current time.
package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/sim"
	"github.com/timallfrey/tbs-sim/internal/sim/scenario"
)

// Request starts a run.
type Request struct {
	Scenario string  `json:"scenario"` // "" = fresh air everywhere, no events
	Speed    float64 `json:"speed"`    // × real time, 0–600; 0 = flat out
	// Duration is the plant time to run ("12h"; "" = the scenario's
	// length). KeepRunning carries on past it, the gases holding their
	// final values; otherwise the sim pauses there.
	Duration    string `json:"duration"`
	KeepRunning bool   `json:"keep_running"`
}

// Status is what the bench is doing.
type Status struct {
	Run         int       `json:"run"` // increments with every run started
	Scenario    string    `json:"scenario"`
	Description string    `json:"description,omitempty"`
	Site        string    `json:"site"`   // the bench's site config (its plant)
	Config      string    `json:"config"` // its file
	Speed       float64   `json:"speed"`
	State       string    `json:"state"` // running, paused, ended
	Begin       time.Time `json:"begin"` // plant time at t = 0
	Now         time.Time `json:"now"`   // plant clock
	ElapsedS    float64   `json:"elapsed_s"`
	DurationS   float64   `json:"duration_s"` // the end; 0 = runs until stopped
	KeepRunning bool      `json:"keep_running"`
	StartedAt   time.Time `json:"started_at"` // wall time the run started
}

// ScenarioInfo is a scenario the bench can run.
type ScenarioInfo struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	DurationS   float64 `json:"duration_s"`
}

// Options configure a controller.
type Options struct {
	Config     *config.Config
	ConfigPath string
	Scenarios  string // directory of scenario YAML
	FakeApp    bool
	// WallWatchdog times the app heartbeat in wall time (a real app is
	// connected).
	WallWatchdog bool
	StatusEvery  time.Duration // sim time between status summaries; 0 = none
	Log          *slog.Logger
	OnEvent      func(sim.Event)
	OnComms      func(up bool)
	// OnSim is called with each new sim before it runs (point the tag
	// server and the GC endpoint at it).
	OnSim func(*sim.Sim)
	// OnEnd is called when a run reaches its end without KeepRunning.
	OnEnd func()
}

// Controller runs one sim at a time.
type Controller struct {
	o Options

	mu     sync.Mutex
	s      *sim.Sim
	st     Status
	until  time.Duration // elapsed plant time to stop at; 0 = never
	cancel context.CancelFunc
	done   chan struct{}
	ctx    context.Context
}

// New returns a controller; Start begins the first run.
func New(ctx context.Context, o Options) *Controller {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Controller{o: o, ctx: ctx}
}

// Start begins a run, replacing the current one. first sets the PLC's start
// for the first run (cold, defaults, blank, start time); later runs keep the
// PLC's active parameters instead.
func (c *Controller) Start(req Request, first *sim.Options) (Status, error) {
	if req.Speed < 0 || req.Speed > 600 {
		return Status{}, errors.New("speed is 0 (flat out) to 600")
	}
	var scen *scenario.Scenario
	if req.Scenario != "" {
		if !slices.ContainsFunc(c.Scenarios(), func(i ScenarioInfo) bool { return i.Name == req.Scenario }) {
			return Status{}, fmt.Errorf("no scenario %q", req.Scenario)
		}
		sc, err := scenario.Load(filepath.Join(c.o.Scenarios, req.Scenario+".yaml"))
		if err != nil {
			return Status{}, err
		}
		scen = sc
	}
	var until time.Duration
	switch {
	case req.Duration != "":
		d, err := time.ParseDuration(req.Duration)
		if err != nil || d <= 0 {
			return Status{}, fmt.Errorf("duration %q: use e.g. 90m or 12h", req.Duration)
		}
		until = d
	case scen != nil:
		until = scen.Duration.D()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	opts := sim.Options{Config: c.o.Config, Scenario: scen, FakeApp: c.o.FakeApp, OnEvent: c.o.OnEvent, OnComms: c.o.OnComms}
	if first != nil {
		opts.Cold, opts.Defaults, opts.Blank, opts.Start = first.Cold, first.Defaults, first.Blank, first.Start
	} else if c.s != nil {
		prm := c.s.PLC().Snapshot().ParamActive
		opts.Retained = &prm
	}
	s, err := sim.New(opts)
	if err != nil {
		return c.st, err
	}
	if c.o.WallWatchdog {
		s.PLC().UseWallClockWatchdog(time.Now)
	}
	if c.o.OnSim != nil {
		c.o.OnSim(s)
	}
	if err := s.Step(); err != nil { // first scan sets the baseline
		return c.st, err
	}
	name, desc := "", ""
	if scen != nil {
		name, desc = scen.Name, scen.Description
	}
	c.s, c.until = s, until
	c.st = Status{Run: c.st.Run + 1, Scenario: name, Description: desc, Site: c.o.Config.Site.Name, Config: c.o.ConfigPath,
		Speed: req.Speed, KeepRunning: req.KeepRunning, Begin: s.Begin(), StartedAt: time.Now().UTC()}
	if until > 0 && !req.KeepRunning {
		c.st.DurationS = until.Seconds()
	}
	if req.KeepRunning {
		c.until = 0
	}
	c.o.Log.Info("bench run started", "run", c.st.Run, "scenario", orFresh(name), "speed", req.Speed, "until", c.until, "site", c.st.Site)
	c.summary()
	c.goLocked()
	return c.statusLocked(), nil
}

func orFresh(name string) string {
	if name == "" {
		return "(fresh air)"
	}
	return name
}

// goLocked starts the run loop.
func (c *Controller) goLocked() {
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	c.cancel, c.done, c.st.State = cancel, done, "running"
	s, speed, until := c.s, c.st.Speed, c.until
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			chunk := c.o.StatusEvery
			if until > 0 {
				left := until - s.Elapsed()
				if left <= 0 {
					break
				}
				if chunk <= 0 || chunk > left {
					chunk = left
				}
			}
			if err := s.Run(ctx, speed, chunk); err != nil {
				c.o.Log.Error("sim stopped", "err", err)
				return
			}
			if ctx.Err() == nil && c.o.StatusEvery > 0 {
				c.mu.Lock()
				c.summary()
				c.mu.Unlock()
			}
		}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		if c.s == s {
			c.st.State = "ended"
			c.o.Log.Info("bench run ended: paused (start another, or resume to carry on)", "run", c.st.Run, "scenario", orFresh(c.st.Scenario))
		}
		c.mu.Unlock()
		if c.o.OnEnd != nil {
			c.o.OnEnd()
		}
	}()
}

// stopLocked stops the run loop and waits for it.
func (c *Controller) stopLocked() {
	if c.cancel != nil {
		c.cancel()
		done := c.done
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		c.cancel = nil
	}
}

func (c *Controller) summary() {
	if c.s == nil {
		return
	}
	d := c.s.Elapsed().Truncate(time.Second)
	t := fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	for _, line := range c.s.Summary() {
		c.o.Log.Info(line, "t", t, "kind", "status")
	}
}

// Pause stops the clock: the PLC stops scanning, so the app sees comms
// lost until Resume.
func (c *Controller) Pause() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.State == "running" {
		c.stopLocked()
		c.st.State = "paused"
	}
	return c.statusLocked()
}

// Resume carries on; after the end, the run keeps going (gases hold).
func (c *Controller) Resume() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.s != nil && c.st.State != "running" {
		if c.st.State == "ended" {
			c.until, c.st.KeepRunning, c.st.DurationS = 0, true, 0
		}
		c.goLocked()
	}
	return c.statusLocked()
}

// SetSpeed changes the speed of the run.
func (c *Controller) SetSpeed(speed float64) (Status, error) {
	if speed < 0 || speed > 600 {
		return Status{}, errors.New("speed is 0 (flat out) to 600")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	running := c.st.State == "running"
	if running {
		c.stopLocked()
	}
	c.st.Speed = speed
	if running {
		c.goLocked()
	}
	return c.statusLocked(), nil
}

// Status returns what the bench is doing.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *Controller) statusLocked() Status {
	st := c.st
	if c.s != nil {
		st.Now = c.s.Clock()
		st.ElapsedS = st.Now.Sub(st.Begin).Seconds()
	}
	return st
}

// Scenarios lists the scenarios in the scenario directory that fit the
// bench's site config.
func (c *Controller) Scenarios() []ScenarioInfo {
	paths, _ := filepath.Glob(filepath.Join(c.o.Scenarios, "*.yaml"))
	out := []ScenarioInfo{}
	for _, p := range paths {
		sc, err := scenario.Load(p)
		if err != nil || sc.Validate(c.o.Config) != nil {
			continue
		}
		out = append(out, ScenarioInfo{Name: strings.TrimSuffix(filepath.Base(p), ".yaml"), Description: sc.Description, DurationS: sc.Duration.D().Seconds()})
	}
	return out
}

// Handler serves the bench API.
func (c *Controller) Handler() http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /bench", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"status": c.Status(), "scenarios": c.Scenarios()}, nil)
	})
	mux.HandleFunc("POST /bench/run", func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			reply(w, nil, fmt.Errorf("body: %w", err))
			return
		}
		st, err := c.Start(req, nil)
		reply(w, st, err)
	})
	mux.HandleFunc("POST /bench/pause", func(w http.ResponseWriter, _ *http.Request) { reply(w, c.Pause(), nil) })
	mux.HandleFunc("POST /bench/resume", func(w http.ResponseWriter, _ *http.Request) { reply(w, c.Resume(), nil) })
	mux.HandleFunc("POST /bench/speed", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Speed float64 `json:"speed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			reply(w, nil, fmt.Errorf("body: %w", err))
			return
		}
		st, err := c.SetSpeed(body.Speed)
		reply(w, st, err)
	})
	return mux
}

// ScenarioDir finds the scenarios directory: next to the given scenario
// file, else ./scenarios.
func ScenarioDir(scenarioPath string) string {
	if scenarioPath != "" {
		return filepath.Dir(scenarioPath)
	}
	if _, err := os.Stat("scenarios"); err == nil {
		return "scenarios"
	}
	return ""
}
