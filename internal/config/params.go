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
	p := &contract.Params{ConfigVersion: int32(c.Version)}

	for i := range c.Site.Banks {
		b := &c.Site.Banks[i]
		purge, _, err := c.RestartPurge(b)
		if err != nil {
			return nil, fmt.Errorf("bank %s: %w", b.ID, err)
		}
		groups := c.PurgeGroups(b)
		bp := &p.Bank[b.Number-1]
		bp.FlushS = int32(b.Timing.FlushS)
		bp.StabiliseS = int32(b.Timing.StabiliseS)
		bp.ReadWindowS = int32(b.Timing.ReadWindowS)
		bp.RestartPurgeS = int32(math.Ceil(purge.Seconds()))
		bp.RestartStabiliseS = int32(b.Timing.RestartStabiliseS)
		bp.ManualTimeoutS = int32(b.Timing.ManualTimeoutS)
		bp.SampleFlowMinLpm = float32(b.Faults.SampleFlowMinLpm)
		bp.SampleFlowDelayS = int32(b.Faults.SampleFlowDelayS)
		bp.Fitted = true
		for _, a := range b.Analysers {
			bp.AnalyserFitted[a.Slot-1] = true
		}
		bp.Options = c.BankOptionBits(b)
		if b.Plant != nil && b.Plant.Crossover != "" {
			bp.CrossoverBank = int32(c.Bank(b.Plant.Crossover).Number)
		}
		bp.PurgePumps = int32(len(groups))

		group := map[string]int32{}
		for g, ids := range groups {
			for _, id := range ids {
				group[id] = int32(g + 1)
			}
		}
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
			pp.Fitted = true
			pp.Bank = int32(b.Number)
			pp.PurgeGroup = group[pt.ID]
		}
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
