// Package gcclient reads analyses from the direct-sampling GC (PLAN.md §9,
// M6). The GC isn't part of the PLC contract: the PLC only routes a tube to
// a bank's GC tap, and the GC reports its analyses on its own interface.
//
// The PoC protocol (the bench GC in tbs-sim serves it at /gc) is JSON over
// HTTP:
//
//	GET /gc?after=N
//	{"boot":"…","latest":12,"results":[{"seq":12,"tap":1,
//	  "injected_at":"2026-12-02T03:04:05Z","analysed_at":"…",
//	  "gases":{"h2_pct":0.04,"co_ppm":120,"n2_pct":78.1,…}}]}
//
// Results come oldest first, numbered by seq. boot changes when the GC
// restarts (its numbering starts again). tap is the bank slot (1–4) whose
// GC tap the gas came through; the GC doesn't know points. Gas keys are the
// lab keys, units in the names; a gas the GC doesn't report is absent.
// A real GC gets a driver that serves the same shape.
package gcclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Result is one GC analysis.
type Result struct {
	Seq        int64              `json:"seq"`
	Tap        int                `json:"tap"`
	InjectedAt time.Time          `json:"injected_at"`
	AnalysedAt time.Time          `json:"analysed_at"`
	Gases      map[string]float64 `json:"gases"`
}

// Batch is one answer from the GC.
type Batch struct {
	Boot    string   `json:"boot"`
	Latest  int64    `json:"latest"`
	Results []Result `json:"results"`
}

// Client fetches from a GC endpoint.
type Client struct {
	URL  string
	HTTP *http.Client
}

// Fetch returns the analyses after seq.
func (c *Client) Fetch(ctx context.Context, after int64) (*Batch, error) {
	u, err := url.Parse(c.URL)
	if err != nil {
		return nil, fmt.Errorf("gc: %w", err)
	}
	q := u.Query()
	q.Set("after", strconv.FormatInt(after, 10))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("gc: %w", err)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gc: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gc: %s answered %s", c.URL, resp.Status)
	}
	var b Batch
	if err := json.NewDecoder(resp.Body).Decode(&b); err != nil {
		return nil, fmt.Errorf("gc: %w", err)
	}
	return &b, nil
}
