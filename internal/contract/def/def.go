// Package def loads the tag contract definition (internal/contract/contract.yaml)
// and generates code from it. It is the contract's single source of truth
// (PLAN.md §6): Go types now, Logix L5X UDTs later, from the same file.
//
// It must not import internal/contract, which is generated from it.
package def

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"

	"gopkg.in/yaml.v3"
)

// Contract is the whole definition file.
type Contract struct {
	ProgramVersion int        `yaml:"program_version"`
	Constants      []Constant `yaml:"constants"`
	UDTs           []UDT      `yaml:"udts"`
	Tags           []Tag      `yaml:"tags"`
	Enums          []Enum     `yaml:"enums"`
	Codes          []Codes    `yaml:"codes"`
	Bits           []Bits     `yaml:"bits"`
}

// Constant is a named integer, used for array sizes.
type Constant struct {
	Name  string `yaml:"name"`
	Value int    `yaml:"value"`
	Doc   string `yaml:"doc"`
}

// UDT is a user-defined type (TBS_<Name> on the PLC).
type UDT struct {
	Name    string   `yaml:"name"`
	Doc     string   `yaml:"doc"`
	Words   bool     `yaml:"words"` // generate the checksum word encoding rooted here
	Members []Member `yaml:"members"`
}

// Member is one UDT member.
type Member struct {
	Name  string `yaml:"name"`
	Type  string `yaml:"type"` // BOOL, DINT, LINT, REAL or a UDT name
	Dim   any    `yaml:"dim"`  // array size: a number or a constant name; nil = scalar
	Doc   string `yaml:"doc"`
	Words *bool  `yaml:"words"` // false = excluded from the word encoding
}

// Tag is a controller-scope tag.
type Tag struct {
	Name  string `yaml:"name"`  // e.g. TBS_System
	Const string `yaml:"const"` // Go constant for the name
	Field string `yaml:"field"` // field in the Go Tags struct
	Type  string `yaml:"type"`
	Dim   any    `yaml:"dim"`
	Dir   string `yaml:"dir"` // in = PLC → app, out = app → PLC (app-writable)
	Doc   string `yaml:"doc"`
}

// Enum is a typed DINT enumeration.
type Enum struct {
	Name   string      `yaml:"name"`
	Doc    string      `yaml:"doc"`
	Parse  bool        `yaml:"parse"` // generate Parse<Name>
	Values []EnumValue `yaml:"values"`
}

// EnumValue is one enumerator. Const may be empty (a name for String only).
type EnumValue struct {
	Const string `yaml:"const"`
	Value int    `yaml:"value"`
	Name  string `yaml:"name"`
	Doc   string `yaml:"doc"`
}

// Codes is a group of untyped DINT constants.
type Codes struct {
	Name   string      `yaml:"name"`
	Doc    string      `yaml:"doc"`
	Values []CodeValue `yaml:"values"`
}

// CodeValue is one untyped constant.
type CodeValue struct {
	Const string `yaml:"const"`
	Value int    `yaml:"value"`
	Doc   string `yaml:"doc"`
}

// Bits is a group of single-bit DINT masks.
type Bits struct {
	Name   string     `yaml:"name"`
	Doc    string     `yaml:"doc"`
	Values []BitValue `yaml:"values"`
}

// BitValue is one bit.
type BitValue struct {
	Const string `yaml:"const"`
	Bit   int    `yaml:"bit"`
	Doc   string `yaml:"doc"`
}

// Atomic Logix types and their Go equivalents.
var atomics = map[string]string{"BOOL": "bool", "DINT": "int32", "LINT": "int64", "REAL": "float32"}

// Load reads and checks a definition file.
func Load(path string) (*Contract, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("contract definition: %w", err)
	}
	return Parse(b)
}

// Parse decodes and checks a definition.
func Parse(b []byte) (*Contract, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Contract
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("contract definition: %w", err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("contract definition: %w", err)
	}
	return &c, nil
}

var ident = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// Logix names: at most 40 characters, letters, digits and underscores.
var logixName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)

func (c *Contract) check() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	names := map[string]bool{}
	unique := func(n, what string) {
		if !ident.MatchString(n) {
			bad("%s %q: not a Go/Logix identifier", what, n)
		}
		if names[n] {
			bad("%s %q: name used twice", what, n)
		}
		names[n] = true
	}
	if c.ProgramVersion < 1 {
		bad("program_version must be >= 1")
	}
	for _, k := range c.Constants {
		unique(k.Name, "constant")
	}
	udts := map[string]*UDT{}
	for i := range c.UDTs {
		u := &c.UDTs[i]
		unique(u.Name, "udt")
		udts[u.Name] = u
	}
	for _, u := range c.UDTs {
		seen := map[string]bool{}
		for _, m := range u.Members {
			if !logixName.MatchString(m.Name) || seen[m.Name] {
				bad("udt %s: bad or duplicate member %q", u.Name, m.Name)
			}
			seen[m.Name] = true
			if _, ok := atomics[m.Type]; !ok && udts[m.Type] == nil {
				bad("udt %s.%s: unknown type %q", u.Name, m.Name, m.Type)
			}
			if _, err := c.dim(m.Dim); err != nil {
				bad("udt %s.%s: %v", u.Name, m.Name, err)
			}
		}
	}
	for _, t := range c.Tags {
		unique(t.Const, "tag const")
		if !logixName.MatchString(t.Name) {
			bad("tag %q: not a Logix name", t.Name)
		}
		if _, ok := atomics[t.Type]; !ok && udts[t.Type] == nil {
			bad("tag %s: unknown type %q", t.Name, t.Type)
		}
		if t.Dir != "in" && t.Dir != "out" {
			bad("tag %s: dir must be in or out", t.Name)
		}
		if _, err := c.dim(t.Dim); err != nil {
			bad("tag %s: %v", t.Name, err)
		}
	}
	for _, e := range c.Enums {
		unique(e.Name, "enum")
		vals := map[int]bool{}
		for _, v := range e.Values {
			if v.Const != "" {
				unique(v.Const, "enum const")
			}
			if vals[v.Value] {
				bad("enum %s: value %d used twice", e.Name, v.Value)
			}
			vals[v.Value] = true
		}
	}
	for _, g := range c.Codes {
		vals := map[int]bool{}
		for _, v := range g.Values {
			unique(v.Const, "code")
			if vals[v.Value] {
				bad("codes %s: value %d used twice", g.Name, v.Value)
			}
			vals[v.Value] = true
		}
	}
	for _, g := range c.Bits {
		used := map[int]bool{}
		for _, v := range g.Values {
			unique(v.Const, "bit")
			if v.Bit < 0 || v.Bit > 30 || used[v.Bit] {
				bad("bits %s.%s: bad or duplicate bit %d", g.Name, v.Const, v.Bit)
			}
			used[v.Bit] = true
		}
	}
	return errors.Join(errs...)
}

// dim resolves an array size: 0 for a scalar.
func (c *Contract) dim(d any) (int, error) {
	switch v := d.(type) {
	case nil:
		return 0, nil
	case int:
		if v < 1 {
			return 0, fmt.Errorf("array size %d", v)
		}
		return v, nil
	case string:
		for _, k := range c.Constants {
			if k.Name == v {
				return k.Value, nil
			}
		}
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n, nil
		}
		return 0, fmt.Errorf("unknown array size %q", v)
	}
	return 0, fmt.Errorf("bad array size %v", d)
}

// UDT returns the named UDT, or nil.
func (c *Contract) UDT(name string) *UDT {
	for i := range c.UDTs {
		if c.UDTs[i].Name == name {
			return &c.UDTs[i]
		}
	}
	return nil
}
