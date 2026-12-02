package def

import (
	"bytes"
	"fmt"
	"go/format"
	"strings"
)

// GoSource generates package contract's types from the definition, gofmt'd.
func (c *Contract) GoSource() ([]byte, error) {
	g := &gen{c: c}
	g.p("// Code generated from contract.yaml by internal/contract/def/gen; DO NOT EDIT.")
	g.p("// Edit contract.yaml and run: go generate ./internal/contract")
	g.p("")
	g.p("package contract")
	g.p("")
	g.p(`import (`)
	g.p(`"fmt"`)
	g.p(`"math"`)
	g.p(`)`)
	g.p("")
	g.p("// ProgramVersion is the standard PLC program version this contract describes.")
	g.p("// The PLC reports it in System.ProgramVersion; packages name the one they need.")
	g.p("const ProgramVersion = %d", c.ProgramVersion)
	g.p("")
	g.p("// Topology maxima. Nothing else in the code base may assume a smaller system.")
	g.p("const (")
	for _, k := range c.Constants {
		g.p("%s = %d%s", k.Name, k.Value, trail(k.Doc))
	}
	g.p(")")
	g.tags()
	for _, u := range c.UDTs {
		g.udt(&u)
	}
	for _, e := range c.Enums {
		g.enum(&e)
	}
	for _, grp := range c.Codes {
		g.p("")
		g.doc(grp.Doc)
		g.p("const (")
		for _, v := range grp.Values {
			g.p("%s int32 = %d%s", v.Const, v.Value, trail(v.Doc))
		}
		g.p(")")
	}
	for _, grp := range c.Bits {
		g.p("")
		g.doc(grp.Doc)
		g.p("const (")
		for _, v := range grp.Values {
			g.p("%s int32 = 1 << %d%s", v.Const, v.Bit, trail(v.Doc))
		}
		g.p(")")
	}
	if err := g.words(); err != nil {
		return nil, err
	}
	out, err := format.Source(g.b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("generated Go does not parse: %w\n%s", err, g.b.String())
	}
	return out, nil
}

type gen struct {
	c *Contract
	b bytes.Buffer
}

func (g *gen) p(f string, a ...any) { fmt.Fprintf(&g.b, f+"\n", a...) }

func (g *gen) doc(s string) {
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		g.p("// %s", l)
	}
}

func trail(doc string) string {
	if doc == "" {
		return ""
	}
	return " // " + doc
}

func (g *gen) goType(typ string, dim any) string {
	t := typ
	if a, ok := atomics[typ]; ok {
		t = a
	}
	if dim == nil {
		return t
	}
	return fmt.Sprintf("[%v]%s", dim, t)
}

func (g *gen) tags() {
	g.p("")
	g.p("// Controller-scope tag names.")
	g.p("const (")
	for _, t := range g.c.Tags {
		g.p("%s = %q%s", t.Const, t.Name, trail(t.Doc))
	}
	g.p(")")
	g.p("")
	g.p("// Tags is every controller-scope tag in the contract: what a client sees")
	g.p("// when it reads the whole PLC.")
	g.p("type Tags struct {")
	for _, t := range g.c.Tags {
		g.p("%s %s", t.Field, g.goType(t.Type, t.Dim))
	}
	g.p("}")
	g.p("")
	g.p("// TagNames maps each controller-scope tag name to its Tags field name.")
	g.p("var TagNames = map[string]string{")
	for _, t := range g.c.Tags {
		g.p("%s: %q,", t.Const, t.Field)
	}
	g.p("}")
	g.p("")
	g.p("// AppWritable lists the tags the app may write. Everything else is PLC → app.")
	g.p("var AppWritable = map[string]bool{")
	for _, t := range g.c.Tags {
		if t.Dir == "out" {
			g.p("%s: true,", t.Const)
		}
	}
	g.p("}")
}

func (g *gen) udt(u *UDT) {
	g.p("")
	g.doc(u.Doc)
	g.p("type %s struct {", u.Name)
	for _, m := range u.Members {
		g.p("%s %s%s", m.Name, g.goType(m.Type, m.Dim), trail(m.Doc))
	}
	g.p("}")
}

func (g *gen) enum(e *Enum) {
	g.p("")
	g.doc(e.Doc)
	g.p("type %s int32", e.Name)
	g.p("")
	g.p("const (")
	for _, v := range e.Values {
		if v.Const != "" {
			g.p("%s %s = %d%s", v.Const, e.Name, v.Value, trail(v.Doc))
		}
	}
	g.p(")")
	g.p("")
	g.p("func (v %s) String() string {", e.Name)
	g.p("switch v {")
	for _, v := range e.Values {
		g.p("case %d:", v.Value)
		g.p("return %q", v.Name)
	}
	g.p("}")
	g.p(`return fmt.Sprintf("%s(%%d)", int32(v))`, e.Name)
	g.p("}")
	if e.Parse {
		g.p("")
		g.p("// Parse%s returns the value with the given name, as printed by String.", e.Name)
		g.p("func Parse%s(name string) (%s, bool) {", e.Name, e.Name)
		g.p("switch name {")
		for _, v := range e.Values {
			g.p("case %q:", v.Name)
			g.p("return %d, true", v.Value)
		}
		g.p("}")
		g.p("return 0, false")
		g.p("}")
	}
}

// words generates the checksum word encoding for every UDT marked words:
// every member becomes one 32-bit word (BOOL → 0/1, DINT → its bits, REAL →
// its IEEE 754 bits), arrays element by element, in declaration order.
func (g *gen) words() error {
	counts := map[string]int{}
	var count func(name string) (int, error)
	count = func(name string) (int, error) {
		if n, ok := counts[name]; ok {
			return n, nil
		}
		u := g.c.UDT(name)
		n := 0
		for _, m := range u.Members {
			if m.Words != nil && !*m.Words {
				continue
			}
			k := 1
			switch m.Type {
			case "BOOL", "DINT", "REAL":
			case "LINT":
				return 0, fmt.Errorf("%s.%s: LINT has no one-word encoding", name, m.Name)
			default:
				var err error
				if k, err = count(m.Type); err != nil {
					return 0, err
				}
			}
			d, _ := g.c.dim(m.Dim)
			n += k * max(d, 1)
		}
		counts[name] = n
		return n, nil
	}
	var roots []string
	for _, u := range g.c.UDTs {
		if u.Words {
			roots = append(roots, u.Name)
			if _, err := count(u.Name); err != nil {
				return err
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	var order []string // UDTs in the encoding, in definition order
	for _, u := range g.c.UDTs {
		if _, ok := counts[u.Name]; ok {
			order = append(order, u.Name)
		}
	}
	g.p("")
	g.p("// Word counts of the checksum encoding (PLAN.md §6.5).")
	g.p("const (")
	for _, n := range order {
		g.p("%sWords = %d", n, counts[n])
	}
	g.p(")")
	for _, n := range roots {
		g.p("")
		g.p("// Words returns the canonical encoding the checksum is computed over. The PLC")
		g.p("// must produce the same sequence: every member one 32-bit word (BOOL → 0 or 1,")
		g.p("// DINT → its two's complement bits, REAL → its IEEE 754 bits), arrays element")
		g.p("// by element, members in declaration order; members marked words: false in")
		g.p("// contract.yaml are left out.")
		g.p("func (v *%s) Words() []uint32 { return v.appendWords(make([]uint32, 0, %sWords)) }", n, n)
	}
	for _, n := range order {
		u := g.c.UDT(n)
		g.p("")
		g.p("func (v *%s) appendWords(w []uint32) []uint32 {", n)
		for _, m := range u.Members {
			if m.Words != nil && !*m.Words {
				continue
			}
			if m.Dim == nil {
				g.p("w = %s", wordExpr(m.Type, "v."+m.Name))
				continue
			}
			g.p("for i := range v.%s {", m.Name)
			g.p("w = %s", wordExpr(m.Type, "v."+m.Name+"[i]"))
			g.p("}")
		}
		g.p("return w")
		g.p("}")
	}
	return nil
}

func wordExpr(typ, x string) string {
	switch typ {
	case "BOOL":
		return "append(w, boolWord(" + x + "))"
	case "DINT":
		return "append(w, uint32(" + x + "))"
	case "REAL":
		return "append(w, math.Float32bits(" + x + "))"
	}
	return x + ".appendWords(w)"
}
