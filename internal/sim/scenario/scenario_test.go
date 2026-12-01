package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/config"
)

func TestShippedScenariosLoad(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "scenarios", "*.yaml"))
	if len(files) < 3 {
		t.Fatalf("found %d scenarios, want ≥ 3", len(files))
	}
	for _, f := range files {
		s, err := Load(f)
		if err != nil {
			t.Error(err)
			continue
		}
		cfg, err := config.Load(s.ConfigPath())
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if err := s.Validate(cfg); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

const head = "name: x\nduration: 1h\n"

func TestLoadErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"no name", "duration: 1h\n", "name is required"},
		{"bad duration", "name: x\nduration: soon\n", "soon"},
		{"bad start", head + "start: lukewarm\n", "lukewarm"},
		{"unknown field", head + "evnts: []\n", "evnts"},
		{"two actions", head + "events:\n  - {at: 1m, tube: {point: P01, condition: blocked}, ups: {mains: false}}\n", "exactly one"},
		{"no action", head + "events:\n  - {at: 1m}\n", "exactly one"},
		{"bad tube condition", head + "events:\n  - {at: 1m, tube: {point: P01, condition: squashed}}\n", "squashed"},
		{"set with over", head + "events:\n  - {at: 1m, gas: {point: P01, set: {co_ppm: 5}, over: 1m}}\n", "over only applies"},
		{"ramp without over", head + "events:\n  - {at: 1m, gas: {point: P01, ramp: {co_ppm: 5}}}\n", "positive over"},
		{"empty gas", head + "events:\n  - {at: 1m, gas: {point: P01, set: {}}}\n", "no gases"},
		{"bad alarm", head + "events:\n  - {at: 1m, room: {alarms: [smoke]}}\n", "smoke"},
		{"bad command", head + "events:\n  - {at: 1m, cmd: {code: Explode}}\n", "Explode"},
	}
	dir := t.TempDir()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "s.yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want mention of %q", err, tc.want)
			}
		})
	}
}

func TestValidateAgainstConfig(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "..", "configs", "2x20.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "s.yaml")
	body := head + `points:
  P99: {co_ppm: 1}
events:
  - {at: 1m, tube: {point: P77, condition: leak}}
  - {at: 2m, analyser: {analyser: C-LO, condition: fault}}
  - {at: 3m, cmd: {code: SampleNow, bank: Z, point: P01}}
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Validate(cfg)
	for _, want := range []string{`"P99"`, `"P77"`, `"C-LO"`, `"Z"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want mention of %s", err, want)
		}
	}
}

func TestEventsSortedByTime(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.yaml")
	body := head + `events:
  - {at: 30m, ups: {mains: true}}
  - {at: 10m, ups: {mains: false}}
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Events[0].At.D() > s.Events[1].At.D() {
		t.Error("events not sorted by time")
	}
}
