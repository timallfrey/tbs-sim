package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/timallfrey/tbs-sim/internal/contract"

	"gopkg.in/yaml.v3"
)

// Load reads, validates and resolves a site config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("load config %s: %w", path, err)
	}
	return c, nil
}

// Parse decodes, validates and resolves a site config. Unknown fields are
// errors, so a typo can't silently drop a setting. A validation failure
// returns a *ValidationError listing every problem found.
func Parse(b []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("config is empty")
		}
		return nil, fmt.Errorf("decode: %w", err)
	}
	if err := c.prepare(); err != nil {
		return nil, err
	}
	return &c, nil
}

var nonID = regexp.MustCompile(`[^a-z0-9]+`)

// Clone returns an independent, validated copy (for layering operational
// settings over the active package's config).
func (c *Config) Clone() (*Config, error) {
	b, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Check validates a config again after changes (e.g. operational settings
// applied to a clone).
func (c *Config) Check() error { return c.validate() }

// prepare applies defaults, validates, and assigns contract numbers.
func (c *Config) prepare() error {
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return err
	}
	c.assignNumbers()
	return nil
}

func (c *Config) applyDefaults() {
	if c.Site.ID == "" {
		c.Site.ID = strings.Trim(nonID.ReplaceAllString(strings.ToLower(c.Site.Name), "-"), "-")
	}
	for i := range c.Site.Points {
		if c.Site.Points[i].Priority == 0 {
			c.Site.Points[i].Priority = 1
		}
	}
}

// assignNumbers gives banks, analysers and points their 1-based tag contract
// numbers. Banks are numbered in config order. Analysers are numbered by
// bank slot (PLAN.md §6.6): bank b slot s is 2(b−1)+s. Points are numbered
// by bank then manifold port, each bank taking a consecutive block the size
// of its manifold: in a 2×20 site, bank 2 port 1 is point 21.
func (c *Config) assignNumbers() {
	offset := map[string]int{}
	next := 0
	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		b.Number = i + 1
		offset[b.ID] = next
		next += b.ManifoldPorts
		for j := range b.Analysers {
			b.Analysers[j].Slot = j + 1
			b.Analysers[j].Number = int(contract.AnalyserNumber(int32(b.Number), int32(j+1)))
		}
	}
	for i := range c.Site.Points {
		p := &c.Site.Points[i]
		p.Number = offset[p.Bank] + p.ManifoldPort
	}
}
