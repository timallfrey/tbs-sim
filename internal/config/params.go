package config

import (
	"errors"
	"fmt"
	"math"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Topology returns the topology the config gives the PLC: which banks are
// fitted and which bank each point number belongs to.
func (c *Config) Topology() *contract.Topology {
	var t contract.Topology
	for _, b := range c.Site.Banks {
		t.BankFitted[b.Number-1] = true
	}
	for _, p := range c.Site.Points {
		t.PointBank[p.Number-1] = int32(c.Bank(p.Bank).Number)
	}
	return &t
}

func f32(v *float64) float32 {
	if v == nil {
		return 0
	}
	return float32(*v)
}

// HasLRBeacon reports whether the last-resort beacon/siren is fitted.
func (c *Config) HasLRBeacon() bool { return c.Site.LastResort != nil && c.Site.LastResort.Beacon }

// BankOptionBits returns a bank's contract BankOption bits.
func (c *Config) BankOptionBits(b *Bank) int32 {
	var o int32
	if b.HasBagPort() {
		o |= contract.OptionBagIn | contract.OptionBagOut
	}
	if c.HasGC(b) {
		o |= contract.OptionGC
	}
	if b.Plant != nil && b.Plant.Crossover != "" {
		o |= contract.OptionCrossover
	}
	for _, g := range b.FittedCalGases() {
		o |= calGasOption[g]
	}
	return o
}

var calGasOption = map[string]int32{
	CalZero: contract.OptionCalZero, CalSpanCO: contract.OptionSpanCO, CalSpanCO2: contract.OptionSpanCO2,
	CalSpanCH4: contract.OptionSpanCH4, CalAirAR: contract.OptionAirAnalyserRm, CalAirPR: contract.OptionAirPumpRm,
}

// Params builds the parameter block the app pushes to the PLC, topology
// included, and checks it with the same validation the PLC applies. c must
// come from Load or Parse.
func (c *Config) Params() (*contract.Params, error) {
	p := c.TopologyParams()
	p.ConfigVersion = int32(c.Version)

	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		purge, _, err := c.RestartPurge(b)
		if err != nil {
			return nil, fmt.Errorf("bank %s: %w", b.ID, err)
		}
		bp := &p.Bank[b.Number-1]
		bp.FlushS = int32(b.Timing.FlushS)
		bp.StabiliseS = int32(b.Timing.StabiliseS)
		bp.ReadWindowS = int32(b.Timing.ReadWindowS)
		bp.RestartPurgeS = int32(math.Ceil(purge.Seconds()))
		bp.RestartStabiliseS = int32(b.Timing.RestartStabiliseS)
		bp.ManualTimeoutS = int32(b.Timing.ManualTimeoutS)
		bp.SampleFlowMinLpm = float32(b.Faults.SampleFlowMinLpm)
		bp.SampleFlowDelayS = int32(b.Faults.SampleFlowDelayS)
		for order, pt := range c.BankPoints(b) {
			tf := c.TubeFaults(pt)
			pp := &p.Point[pt.Number-1]
			pp.Enabled = pt.IsEnabled()
			pp.SeqOrder = int32(order + 1)
			pp.Priority = int32(pt.Priority)
			pp.PurgeFlowMinLpm = float32(tf.PurgeFlowMinLpm)
			pp.PurgeFlowMaxLpm = float32(tf.PurgeFlowMaxLpm)
			pp.PurgeVacMinKPa = float32(tf.PurgeVacuumMinKPa)
			pp.PurgeVacMaxKPa = float32(tf.PurgeVacuumMaxKPa)
			pp.TubeFaultDelayS = int32(tf.DelayS)
			if lr := c.PointLastResort(pt); lr.Enabled {
				pp.LREnabled, pp.LRApply = true, lr.Limits.Apply()
				pp.LRCOHiHiPpm = f32(lr.Limits.COPpm)
				pp.LRCH4HiHiPct = f32(lr.Limits.CH4Pct)
				pp.LRO2LoLoPct = f32(lr.Limits.O2Pct)
			}
		}
	}
	if lr := c.Site.LastResort; lr != nil {
		p.Site.LRHystCOPpm = float32(lr.Hysteresis.COPpm)
		p.Site.LRHystCH4Pct = float32(lr.Hysteresis.CH4Pct)
		p.Site.LRHystO2Pct = float32(lr.Hysteresis.O2Pct)
		p.Site.LRMinOnS = int32(lr.MinOnS)
	}

	if errs := p.Validate(); len(errs) > 0 {
		all := make([]error, len(errs))
		for i, e := range errs {
			all[i] = e
		}
		return nil, fmt.Errorf("parameter block failed PLC validation: %w", errors.Join(all...))
	}
	return p, nil
}
