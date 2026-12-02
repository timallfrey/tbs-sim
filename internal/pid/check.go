package pid

import (
	"fmt"
	"slices"

	"github.com/timallfrey/tbs-sim/internal/config"
)

// Sheets generates every P&ID sheet for a config: the overview, then one
// per bank in config order.
func Sheets(cfg *config.Config) ([]*Sheet, error) {
	ov, err := OverviewSheet(cfg)
	if err != nil {
		return nil, err
	}
	out := []*Sheet{ov}
	for _, b := range cfg.Site.Banks {
		s, err := BankSheet(cfg, b.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// Problem is one failed P&ID check.
type Problem struct {
	Sheet   string `json:"sheet"`
	Msg     string `json:"msg"`
	Warning bool   `json:"warning,omitempty"` // an override that no longer applies: reported, never an error
}

// Errors returns the problems that aren't warnings.
func Errors(ps []Problem) []Problem {
	var out []Problem
	for _, p := range ps {
		if !p.Warning {
			out = append(out, p)
		}
	}
	return out
}

func (p Problem) String() string { return p.Sheet + ": " + p.Msg }

// Check proves the generated P&IDs against the config (PLAN.md §17):
// every device and instrument is on screen (drawn or in a sheet's
// ancillary panel), every bind resolves to a config ID of the right bank,
// every symbol that needs a bind has one, and every pipe starts and ends
// on its ports and runs only horizontally and vertically. Overrides that
// no longer apply are reported too.
func Check(cfg *config.Config, sheets []*Sheet) []Problem {
	var out []Problem
	bad := func(sheet, f string, a ...any) { out = append(out, Problem{Sheet: sheet, Msg: fmt.Sprintf(f, a...)}) }

	devices, instruments := map[string]config.PlantDevice{}, map[string]config.PlantInstrument{}
	for _, d := range cfg.PlantDevices() {
		devices[d.ID] = d
	}
	for _, in := range cfg.PlantInstruments() {
		instruments[in.ID] = in
	}
	onScreen := map[string]bool{}
	for _, s := range sheets {
		for _, a := range s.Ancillary {
			onScreen[a.Kind+":"+a.ID] = true
		}
		for _, d := range s.Dropped {
			out = append(out, Problem{s.ID, "override no longer applies: " + d, true})
		}
		ports := map[string]Pt{}
		for _, n := range s.Nodes {
			for p, pt := range n.Ports {
				ports[n.ID+"."+p] = pt
			}
			sym := Catalogue[n.Symbol]
			if n.Bind == nil {
				if len(sym.Binds) > 0 && !slices.Contains(sym.Binds, "") && !n.Plain {
					bad(s.ID, "node %s (%s) is not bound", n.ID, n.Symbol)
				}
				continue
			}
			key := n.Bind.Kind + ":" + n.Bind.ID
			onScreen[key] = true
			if !slices.Contains(sym.Binds, n.Bind.Kind) {
				bad(s.ID, "node %s: a %s can't bind a %s", n.ID, n.Symbol, n.Bind.Kind)
			}
			switch n.Bind.Kind {
			case "device":
				d, ok := devices[n.Bind.ID]
				if !ok {
					bad(s.ID, "node %s: no device %q", n.ID, n.Bind.ID)
				} else if s.Bank != "" && d.Bank != s.Bank {
					bad(s.ID, "node %s: device %s belongs to bank %s", n.ID, d.ID, d.Bank)
				}
			case "instrument":
				in, ok := instruments[n.Bind.ID]
				if !ok {
					bad(s.ID, "node %s: no instrument %q", n.ID, n.Bind.ID)
				} else if s.Bank != "" && in.Bank != "" && in.Bank != s.Bank {
					bad(s.ID, "node %s: instrument %s belongs to bank %s", n.ID, in.ID, in.Bank)
				}
			case "point":
				if p := cfg.Point(n.Bind.ID); p == nil || s.Bank != "" && p.Bank != s.Bank {
					bad(s.ID, "node %s: bank has no point %q", n.ID, n.Bind.ID)
				}
			case "bank":
				if cfg.Bank(n.Bind.ID) == nil {
					bad(s.ID, "node %s: no bank %q", n.ID, n.Bind.ID)
				}
			case "calgas":
				if b := cfg.Bank(s.Bank); b == nil || !slices.Contains(b.FittedCalGases(), n.Bind.ID) {
					bad(s.ID, "node %s: bank has no %s inlet", n.ID, n.Bind.ID)
				}
			case "system":
				if !slices.Contains([]string{"plc", "room", "power", "purge", "lastresort"}, n.Bind.ID) {
					bad(s.ID, "node %s: unknown system status %q", n.ID, n.Bind.ID)
				}
			default:
				bad(s.ID, "node %s: unknown bind kind %q", n.ID, n.Bind.Kind)
			}
		}
		for _, p := range s.Pipes {
			if p.Points[0] != ports[p.From.Node+"."+p.From.Port] || p.Points[len(p.Points)-1] != ports[p.To.Node+"."+p.To.Port] {
				bad(s.ID, "pipe %s doesn't start and end on its ports", p.ID)
			}
			for i := 1; i < len(p.Points); i++ {
				if a, c := p.Points[i-1], p.Points[i]; a.X != c.X && a.Y != c.Y {
					bad(s.ID, "pipe %s has a diagonal segment", p.ID)
				}
			}
		}
	}
	for _, d := range cfg.PlantDevices() {
		if !onScreen["device:"+d.ID] {
			bad("site", "device %s is on no sheet", d.ID)
		}
	}
	for _, in := range cfg.PlantInstruments() {
		if !onScreen["instrument:"+in.ID] {
			bad("site", "instrument %s is on no sheet", in.ID)
		}
	}
	return out
}
