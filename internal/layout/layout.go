package layout

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/timallfrey/tbs-sim/internal/config"
)

// File is a layout file (layouts/<name>.yaml). Text in binds and labels may
// use {bank} for the bank ID, so one template serves every bank.
type File struct {
	Name        string      `yaml:"name" json:"name"`
	Description string      `yaml:"description" json:"description"`
	Width       float64     `yaml:"width" json:"width"`
	Height      float64     `yaml:"height" json:"height"`
	Generators  []Generator `yaml:"generators" json:"generators"`
	Nodes       []Node      `yaml:"nodes" json:"nodes"`
	Pipes       []Pipe      `yaml:"pipes" json:"pipes"`
}

// Generator expands into nodes and pipes for the bank.
//
// Kind "manifold" draws the sample-point manifold: a tube and a 3-way
// point valve per point (manifold port order) across Width from (X, Y),
// the sample header (junctions joined by pipes) at SampleY ending at the
// junction "<id>-sample-out" at SampleOut, and per purge group a purge
// header at PurgeY+group×PurgeStep running to a purge pump (and its vacuum
// gauge) at PumpX, exhausting to a vent.
type Generator struct {
	Kind      string  `yaml:"kind" json:"kind"`
	ID        string  `yaml:"id" json:"id"`
	X         float64 `yaml:"x" json:"x"`
	Y         float64 `yaml:"y" json:"y"`
	Width     float64 `yaml:"width" json:"width"`
	SampleY   float64 `yaml:"sample_y" json:"sample_y"`
	SampleOut Pt      `yaml:"sample_out" json:"sample_out"`
	PurgeY    float64 `yaml:"purge_y" json:"purge_y"`
	PurgeStep float64 `yaml:"purge_step" json:"purge_step"`
	PumpX     float64 `yaml:"pump_x" json:"pump_x"`
	PumpY     float64 `yaml:"pump_y" json:"pump_y"`
	PumpStep  float64 `yaml:"pump_step" json:"pump_step"`
}

// Node is one symbol on the mimic.
type Node struct {
	ID       string  `yaml:"id" json:"id"`
	Symbol   string  `yaml:"symbol" json:"symbol"`
	X        float64 `yaml:"x" json:"x"`
	Y        float64 `yaml:"y" json:"y"`
	Rotation float64 `yaml:"rotation" json:"rotation"` // degrees clockwise
	Label    string  `yaml:"label" json:"label"`
	Bind     *Bind   `yaml:"bind" json:"bind,omitempty"`
	// Optional nodes are dropped (with their pipes) when their bind doesn't
	// resolve for the bank, e.g. a bank without a GC. Passthrough keeps the
	// line: the two ports listed stay, connected, as a plain fitting.
	Optional    bool      `yaml:"optional" json:"optional,omitempty"`
	Passthrough [2]string `yaml:"passthrough" json:"passthrough,omitempty"`
	// Requires drops this node when the named node was dropped.
	Requires string `yaml:"requires" json:"requires,omitempty"`
}

// Bind ties a node to live data by config ID. Set one field.
type Bind struct {
	Device     string `yaml:"device" json:"device,omitempty"`
	Instrument string `yaml:"instrument" json:"instrument,omitempty"`
	Point      string `yaml:"point" json:"point,omitempty"`
	Bank       string `yaml:"bank" json:"bank,omitempty"`
	CalGas     string `yaml:"calgas" json:"calgas,omitempty"`
}

// Pipe joins two node ports ("node.port"), optionally via corner points.
// Kind: gas (default), signal (instrument line), liquid.
type Pipe struct {
	From string `yaml:"from" json:"from"`
	To   string `yaml:"to" json:"to"`
	Via  []Pt   `yaml:"via" json:"via,omitempty"`
	Kind string `yaml:"kind" json:"kind,omitempty"`
}

// Resolved is a layout applied to one bank: absolute port positions, binds
// resolved to config IDs, generators expanded, optional parts settled.
type Resolved struct {
	Name    string             `json:"name"`
	Bank    string             `json:"bank"`
	Width   float64            `json:"width"`
	Height  float64            `json:"height"`
	Nodes   []RNode            `json:"nodes"`
	Pipes   []RPipe            `json:"pipes"`
	Symbols map[string]*Symbol `json:"symbols"`
}

// RNode is a resolved node.
type RNode struct {
	ID       string        `json:"id"`
	Symbol   string        `json:"symbol"`
	X        float64       `json:"x"`
	Y        float64       `json:"y"`
	Rotation float64       `json:"rotation"`
	Label    string        `json:"label,omitempty"`
	Bind     *RBind        `json:"bind,omitempty"`
	Ports    map[string]Pt `json:"ports"`             // absolute
	Plain    bool          `json:"plain,omitempty"`   // passthrough fitting: ports always connected, no device
	Connect  [][2]string   `json:"connect,omitempty"` // passthrough ports
}

// RBind is a resolved bind: kind (device, instrument, point, bank, calgas) and ID.
type RBind struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// RPipe is a resolved pipe.
type RPipe struct {
	ID     string  `json:"id"`
	From   PortRef `json:"from"`
	To     PortRef `json:"to"`
	Points []Pt    `json:"points"`
	Kind   string  `json:"kind"`
}

// PortRef names a port on a node.
type PortRef struct {
	Node string `json:"node"`
	Port string `json:"port"`
}

// Load reads a layout file by name from dir.
func Load(dir, name string) (*File, error) {
	b, err := os.ReadFile(filepath.Join(dir, name+".yaml"))
	if err != nil {
		return nil, fmt.Errorf("layout %s: %w", name, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("layout %s: %w", name, err)
	}
	return &f, nil
}

func rotate(p Pt, deg float64) Pt {
	r := deg * math.Pi / 180
	s, c := math.Sin(r), math.Cos(r)
	x, y := p.X*c-p.Y*s, p.X*s+p.Y*c
	return Pt{math.Round(x*100) / 100, math.Round(y*100) / 100}
}

func sub(s, bank string) string { return strings.ReplaceAll(s, "{bank}", bank) }

// Resolve applies f to bank bankID of cfg.
func Resolve(f *File, cfg *config.Config, bankID string) (*Resolved, error) {
	bank := cfg.Bank(bankID)
	if bank == nil {
		return nil, fmt.Errorf("unknown bank %q", bankID)
	}
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	nodes := slices.Clone(f.Nodes)
	pipes := slices.Clone(f.Pipes)
	for _, g := range f.Generators {
		n, p, err := expand(g, cfg, bank)
		if err != nil {
			bad("generator %s: %v", g.ID, err)
		}
		nodes, pipes = append(nodes, n...), append(pipes, p...)
	}

	r := &Resolved{Name: f.Name, Bank: bank.ID, Width: f.Width, Height: f.Height, Symbols: map[string]*Symbol{}}
	dropped := map[string]bool{}
	plain := map[string]bool{}
	byID := map[string]*RNode{}
	for _, n := range nodes {
		s, ok := Catalogue[n.Symbol]
		if !ok {
			bad("node %s: unknown symbol %q", n.ID, n.Symbol)
			continue
		}
		if byID[n.ID] != nil {
			bad("node %s: duplicate id", n.ID)
			continue
		}
		rn := RNode{ID: n.ID, Symbol: n.Symbol, X: n.X, Y: n.Y, Rotation: n.Rotation, Label: sub(n.Label, bank.ID), Ports: map[string]Pt{}}
		if n.Bind != nil {
			b, err := resolveBind(n.Bind, cfg, bank)
			switch {
			case err != nil && n.Optional:
				if n.Passthrough[0] == "" {
					dropped[n.ID] = true
					continue
				}
				plain[n.ID] = true
				rn.Plain, rn.Connect = true, [][2]string{n.Passthrough}
			case err != nil:
				bad("node %s: %v", n.ID, err)
			default:
				rn.Bind = b
			}
		}
		for name, off := range s.Ports {
			if plain[n.ID] && name != n.Passthrough[0] && name != n.Passthrough[1] {
				continue
			}
			p := rotate(off, n.Rotation)
			rn.Ports[name] = Pt{n.X + p.X, n.Y + p.Y}
		}
		r.Nodes = append(r.Nodes, rn)
		byID[n.ID] = &r.Nodes[len(r.Nodes)-1]
		r.Symbols[n.Symbol] = s
	}
	// Requires: drop dependants of dropped nodes (repeat until settled).
	for changed := true; changed; {
		changed = false
		for _, n := range nodes {
			if n.Requires != "" && (dropped[n.Requires] || plain[n.Requires]) && !dropped[n.ID] {
				dropped[n.ID], changed = true, true
			}
		}
	}
	r.Nodes = slices.DeleteFunc(r.Nodes, func(n RNode) bool { return dropped[n.ID] })
	byID = map[string]*RNode{}
	for i := range r.Nodes {
		byID[r.Nodes[i].ID] = &r.Nodes[i]
	}

	ref := func(s string) (PortRef, Pt, bool, error) {
		s = sub(s, bank.ID)
		i := strings.LastIndexByte(s, '.')
		if i < 0 {
			return PortRef{}, Pt{}, false, fmt.Errorf("%q: want node.port", s)
		}
		pr := PortRef{s[:i], s[i+1:]}
		if dropped[pr.Node] {
			return pr, Pt{}, true, nil
		}
		n := byID[pr.Node]
		if n == nil {
			return pr, Pt{}, false, fmt.Errorf("%q: unknown node", s)
		}
		p, ok := n.Ports[pr.Port]
		if !ok {
			if plain[pr.Node] {
				return pr, Pt{}, true, nil // a branch off a passthrough fitting goes too
			}
			return pr, Pt{}, false, fmt.Errorf("%q: node has no port %q", s, pr.Port)
		}
		return pr, p, false, nil
	}
	for i, p := range pipes {
		from, fp, fd, err1 := ref(p.From)
		to, tp, td, err2 := ref(p.To)
		if err := errors.Join(err1, err2); err != nil {
			bad("pipe %d (%s → %s): %v", i, p.From, p.To, err)
			continue
		}
		if fd || td {
			continue
		}
		pts := []Pt{fp}
		pts = append(pts, p.Via...)
		pts = append(pts, tp)
		kind := p.Kind
		if kind == "" {
			kind = "gas"
		}
		r.Pipes = append(r.Pipes, RPipe{ID: fmt.Sprintf("p%d", i), From: from, To: to, Points: orthogonal(pts), Kind: kind})
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return r, nil
}

// orthogonal inserts an elbow wherever two consecutive points differ in
// both x and y, so pipes run horizontally and vertically.
func orthogonal(pts []Pt) []Pt {
	out := []Pt{pts[0]}
	for _, p := range pts[1:] {
		q := out[len(out)-1]
		if p.X != q.X && p.Y != q.Y {
			out = append(out, Pt{p.X, q.Y})
		}
		out = append(out, p)
	}
	return out
}

func resolveBind(b *Bind, cfg *config.Config, bank *config.Bank) (*RBind, error) {
	switch {
	case b.Device != "":
		id := sub(b.Device, bank.ID)
		d := cfg.Device(id)
		if d == nil || d.Bank != bank.ID {
			return nil, fmt.Errorf("bank %s has no device %q", bank.ID, id)
		}
		return &RBind{"device", id}, nil
	case b.Instrument != "":
		id := sub(b.Instrument, bank.ID)
		for _, in := range cfg.PlantInstruments() {
			if in.ID == id {
				return &RBind{"instrument", id}, nil
			}
		}
		return nil, fmt.Errorf("no instrument %q", id)
	case b.Point != "":
		id := sub(b.Point, bank.ID)
		if p := cfg.Point(id); p == nil || p.Bank != bank.ID {
			return nil, fmt.Errorf("bank %s has no point %q", bank.ID, id)
		}
		return &RBind{"point", id}, nil
	case b.Bank != "":
		id := sub(b.Bank, bank.ID)
		if cfg.Bank(id) == nil {
			return nil, fmt.Errorf("no bank %q", id)
		}
		return &RBind{"bank", id}, nil
	case b.CalGas != "":
		if _, ok := cfg.CalGas(bank, b.CalGas); !ok {
			return nil, fmt.Errorf("no cal gas %q", b.CalGas)
		}
		return &RBind{"calgas", b.CalGas}, nil
	}
	return nil, errors.New("empty bind")
}

// expand builds a generator's nodes and pipes.
func expand(g Generator, cfg *config.Config, bank *config.Bank) ([]Node, []Pipe, error) {
	if g.Kind != "manifold" {
		return nil, nil, fmt.Errorf("unknown generator kind %q", g.Kind)
	}
	pts := cfg.BankPoints(bank)
	slices.SortFunc(pts, func(a, b *config.Point) int { return a.ManifoldPort - b.ManifoldPort })
	if len(pts) == 0 {
		return nil, nil, errors.New("bank has no points")
	}
	groups := cfg.PurgeGroups(bank)
	groupOf := map[string]int{}
	for gi, grp := range groups {
		for _, id := range grp {
			groupOf[id] = gi + 1
		}
	}
	sp := g.Width / float64(len(pts))
	var nodes []Node
	var pipes []Pipe
	id := func(s string, args ...any) string { return g.ID + "-" + fmt.Sprintf(s, args...) }
	pipe := func(from, to string, via ...Pt) { pipes = append(pipes, Pipe{From: from, To: to, Via: via}) }

	// Sample-header outlet.
	nodes = append(nodes, Node{ID: id("sample-out"), Symbol: "junction", X: g.SampleOut.X, Y: g.SampleOut.Y})
	prevSample := id("sample-out") + ".e"
	prevPurge := map[int]string{}
	for i, p := range pts {
		x := g.X + sp*(float64(i)+0.5)
		tube, valve, js := id("tube-%s", p.ID), id("pv-%s", p.ID), id("js-%s", p.ID)
		// Valve rotated 90°: common at the top (from the tube), a (energised:
		// to the sample header) at the bottom, b (purge) on the left.
		nodes = append(nodes,
			Node{ID: tube, Symbol: "tube", X: x, Y: g.Y, Label: p.ID, Bind: &Bind{Point: p.ID}},
			Node{ID: valve, Symbol: "valve3", X: x, Y: g.Y + 46, Rotation: 90, Bind: &Bind{Device: "PV-" + p.ID}},
			Node{ID: js, Symbol: "junction", X: x, Y: g.SampleY},
		)
		pipe(tube+".out", valve+".c")
		pipe(valve+".a", js+".n")
		pipe(prevSample, js+".w")
		prevSample = js + ".e"

		grp := groupOf[p.ID]
		jp := id("jp-%s", p.ID)
		py := g.PurgeY + float64(grp-1)*g.PurgeStep
		nodes = append(nodes, Node{ID: jp, Symbol: "junction", X: x - 16, Y: py})
		pipe(valve+".b", jp+".n")
		if prev, ok := prevPurge[grp]; ok {
			pipe(prev, jp+".w")
		}
		prevPurge[grp] = jp + ".e"
	}
	for gi := range groups {
		grp := gi + 1
		py := g.PurgeY + float64(gi)*g.PurgeStep
		pumpY := g.PumpY + float64(gi)*g.PumpStep
		pump, vent, gauge := id("purge-%d", grp), id("purge-vent-%d", grp), id("purge-pt-%d", grp)
		nodes = append(nodes,
			Node{ID: pump, Symbol: "purge_pump", X: g.PumpX, Y: pumpY, Label: fmt.Sprintf("Purge %d", grp), Bind: &Bind{Device: fmt.Sprintf("%s-PURGE-%d", bank.ID, grp)}},
			Node{ID: vent, Symbol: "vent", X: g.PumpX + 60, Y: pumpY - 24},
			Node{ID: gauge, Symbol: "gauge", X: g.PumpX + 110, Y: pumpY + 4, Bind: &Bind{Instrument: fmt.Sprintf("%s-PT-PURGE-%d", bank.ID, grp)}},
		)
		if prev, ok := prevPurge[grp]; ok {
			pipe(prev, pump+".in", Pt{g.PumpX - 50, py}, Pt{g.PumpX - 50, pumpY})
		}
		pipe(pump+".out", vent+".in", Pt{g.PumpX + 60, pumpY})
		pipes = append(pipes, Pipe{From: gauge + ".tap", To: pump + ".in", Kind: "signal", Via: []Pt{{g.PumpX + 110, pumpY + 30}, {g.PumpX - 30, pumpY + 30}}})
	}
	return nodes, pipes, nil
}
