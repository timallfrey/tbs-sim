// Package pid generates the P&ID screens from the site config (PLAN.md
// §17). Nothing is hand-drawn: each module type has a hand-written layout
// function (a bank module, the site overview), symbols are bound to config
// devices by construction, and an engineer's tweaks are overrides applied
// on top (nudges, annotations, point order), never bindings.
//
// The result (a Sheet) drives both the HMI's renderer and its live
// flow-path trace, in the site HMI and the Engineering Tool alike.
package pid

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/timallfrey/tbs-sim/internal/config"
)

// Sheet is one generated P&ID screen: absolute positions, binds to config
// IDs, pipes routed between ports.
type Sheet struct {
	ID      string             `json:"id"` // "overview" or "bank-<ID>"
	Name    string             `json:"name"`
	Bank    string             `json:"bank,omitempty"`
	Width   float64            `json:"width"`
	Height  float64            `json:"height"`
	Nodes   []Node             `json:"nodes"`
	Pipes   []Pipe             `json:"pipes"`
	Symbols map[string]*Symbol `json:"symbols"`
	// Ancillary lists bound items the module doesn't draw, for the generic
	// "ancillary devices" panel, so every device is still on screen.
	Ancillary []Bind `json:"ancillary,omitempty"`
	// Dropped lists overrides that no longer apply (their node is gone).
	Dropped []string `json:"dropped_overrides,omitempty"`
}

// Node is one symbol on a sheet.
type Node struct {
	ID       string        `json:"id"`
	Symbol   string        `json:"symbol"`
	X        float64       `json:"x"`
	Y        float64       `json:"y"`
	Rotation float64       `json:"rotation"` // degrees clockwise
	Label    string        `json:"label,omitempty"`
	Bind     *Bind         `json:"bind,omitempty"`
	Ports    map[string]Pt `json:"ports"`             // absolute
	Plain    bool          `json:"plain,omitempty"`   // passthrough fitting: ports always connected, no device
	Connect  [][2]string   `json:"connect,omitempty"` // passthrough ports
	Link     string        `json:"link,omitempty"`    // sheet to open on click (overview blocks)
}

// Bind ties a node to live data by config ID. Kind is device, instrument,
// point, bank, calgas or system.
type Bind struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Pipe joins two node ports.
type Pipe struct {
	ID     string  `json:"id"`
	From   PortRef `json:"from"`
	To     PortRef `json:"to"`
	Points []Pt    `json:"points"`
	Kind   string  `json:"kind"` // gas, signal, liquid
}

// PortRef names a port on a node.
type PortRef struct {
	Node string `json:"node"`
	Port string `json:"port"`
}

// builder collects a sheet's nodes and pipes; finish applies overrides,
// places ports and routes pipes.
type builder struct {
	s     *Sheet
	pipes []pipeSpec
	errs  []error
}

type pipeSpec struct {
	from, to string // "node.port"
	via      []Pt
	kind     string
}

func newBuilder(id, name, bank string, w, h float64) *builder {
	return &builder{s: &Sheet{ID: id, Name: name, Bank: bank, Width: w, Height: h, Symbols: map[string]*Symbol{}}}
}

func (b *builder) node(id, symbol string, x, y, rot float64, label string, bind *Bind) *Node {
	if _, ok := Catalogue[symbol]; !ok {
		b.errs = append(b.errs, fmt.Errorf("node %s: unknown symbol %q", id, symbol))
	}
	b.s.Nodes = append(b.s.Nodes, Node{ID: id, Symbol: symbol, X: x, Y: y, Rotation: rot, Label: label, Bind: bind})
	return &b.s.Nodes[len(b.s.Nodes)-1]
}

func (b *builder) pipe(from, to string, via ...Pt) {
	b.pipes = append(b.pipes, pipeSpec{from, to, via, "gas"})
}

func (b *builder) pipeKind(kind, from, to string, via ...Pt) {
	b.pipes = append(b.pipes, pipeSpec{from, to, via, kind})
}

func device(id string) *Bind     { return &Bind{"device", id} }
func instrument(id string) *Bind { return &Bind{"instrument", id} }

// finish applies the overrides for this sheet, computes absolute ports and
// routes every pipe horizontally and vertically.
func (b *builder) finish(ov *config.PIDOverrides) (*Sheet, error) {
	s := b.s
	byID := map[string]*Node{}
	for i := range s.Nodes {
		n := &s.Nodes[i]
		if byID[n.ID] != nil {
			b.errs = append(b.errs, fmt.Errorf("node %s: duplicate id", n.ID))
		}
		byID[n.ID] = n
	}
	if ov != nil {
		prefix := s.ID + "/"
		for _, key := range sortedKeys(ov.Nudge) {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			n := byID[strings.TrimPrefix(key, prefix)]
			if n == nil {
				s.Dropped = append(s.Dropped, "nudge "+key)
				continue
			}
			d := ov.Nudge[key]
			n.X, n.Y = n.X+d.DX, n.Y+d.DY
		}
		for i, a := range ov.Annotations {
			if a.Sheet == s.ID {
				b.node(fmt.Sprintf("note-%d", i+1), "annotation", a.X, a.Y, 0, a.Text, nil)
			}
		}
	}
	for i := range s.Nodes {
		n := &s.Nodes[i]
		sym := Catalogue[n.Symbol]
		if sym == nil {
			continue
		}
		s.Symbols[n.Symbol] = sym
		n.Ports = map[string]Pt{}
		for name, off := range sym.Ports {
			p := rotate(off, n.Rotation)
			n.Ports[name] = Pt{n.X + p.X, n.Y + p.Y}
		}
	}
	byID = map[string]*Node{}
	for i := range s.Nodes {
		byID[s.Nodes[i].ID] = &s.Nodes[i]
	}
	ref := func(r string) (PortRef, Pt, error) {
		i := strings.LastIndexByte(r, '.')
		if i < 0 {
			return PortRef{}, Pt{}, fmt.Errorf("%q: want node.port", r)
		}
		pr := PortRef{r[:i], r[i+1:]}
		n := byID[pr.Node]
		if n == nil {
			return pr, Pt{}, fmt.Errorf("%q: unknown node", r)
		}
		p, ok := n.Ports[pr.Port]
		if !ok {
			return pr, Pt{}, fmt.Errorf("%q: node has no port %q", r, pr.Port)
		}
		return pr, p, nil
	}
	seen := map[string]bool{}
	for _, p := range b.pipes {
		from, fp, err1 := ref(p.from)
		to, tp, err2 := ref(p.to)
		if err := errors.Join(err1, err2); err != nil {
			b.errs = append(b.errs, fmt.Errorf("pipe %s → %s: %w", p.from, p.to, err))
			continue
		}
		id := p.from + "-" + p.to // stable across regeneration
		if seen[id] {
			b.errs = append(b.errs, fmt.Errorf("pipe %s: duplicate", id))
		}
		seen[id] = true
		pts := append(append([]Pt{fp}, p.via...), tp)
		s.Pipes = append(s.Pipes, Pipe{ID: id, From: from, To: to, Points: orthogonal(pts), Kind: p.kind})
	}
	if len(b.errs) > 0 {
		return nil, fmt.Errorf("sheet %s: %w", s.ID, errors.Join(b.errs...))
	}
	return s, nil
}

func rotate(p Pt, deg float64) Pt {
	r := deg * math.Pi / 180
	s, c := math.Sin(r), math.Cos(r)
	x, y := p.X*c-p.Y*s, p.X*s+p.Y*c
	return Pt{math.Round(x*100) / 100, math.Round(y*100) / 100}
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
		if p != out[len(out)-1] {
			out = append(out, p)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
