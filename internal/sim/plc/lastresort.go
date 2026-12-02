package plc

import (
	"math/bits"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Last-resort limits (PLAN.md §19 layer 1): per-point high-high CO and CH4
// and low-low O2, set by parameters (the point's class in the engineering
// config). They work without the server: the PLC latches them, drives the
// optional beacon, and publishes them with ServerAlarmingLost to the site
// PLC (TBS_SiteIF).
//
// Deliberately simple: a threshold on a completed, valid reading, with
// hysteresis and a minimum on-time. No explosibility, no ratios. A limit is
// judged only when the reading can be trusted: the bank sampling normally
// (not tripped, inhibited, calibrating, purging or on a route) and every
// in-service analyser of the bank healthy for the whole read window.

var lrGases = [...]int32{contract.LRCO, contract.LRCH4, contract.LRO2}

// lastResort evaluates point r.Point's limits on a reading just published.
func (p *PLC) lastResort(b *bankRT, r *contract.Reading) {
	if !p.lrEvaluable(b, r) {
		return
	}
	n := r.Point
	apply := p.tags.ParamActive.LRApplies(n)
	if apply == 0 {
		return
	}
	pp, st := &p.tags.ParamActive.Point[n-1], &p.tags.ParamActive.Site
	// Highest CO/CH4 and lowest O2 of the bank's analysers: an over-range
	// low-range analyser reads low, never high, so the highest is the
	// conservative choice (and the lowest for O2).
	var v contract.Gases
	first := true
	for s := range contract.MaxAnalysersPerBank {
		if !r.AnalyserOK[s] {
			continue
		}
		a := r.Avg[s]
		if first {
			v, first = a, false
			continue
		}
		v.COPpm, v.CO2Pct, v.CH4Pct = max(v.COPpm, a.COPpm), max(v.CO2Pct, a.CO2Pct), max(v.CH4Pct, a.CH4Pct)
		v.O2Pct = min(v.O2Pct, a.O2Pct)
	}
	if first {
		return
	}

	pt := &p.tags.Point[n-1]
	var tripped int32
	for i, g := range []struct{ beyond, clear bool }{
		{v.COPpm >= pp.LRCOHiHiPpm, v.COPpm < pp.LRCOHiHiPpm-st.LRHystCOPpm},
		{v.CH4Pct >= pp.LRCH4HiHiPct, v.CH4Pct < pp.LRCH4HiHiPct-st.LRHystCH4Pct},
		{v.O2Pct <= pp.LRO2LoLoPct, v.O2Pct > pp.LRO2LoLoPct+st.LRHystO2Pct},
	} {
		bit := lrGases[i]
		if apply&bit == 0 {
			continue
		}
		on := pt.LRActive&bit != 0
		switch {
		case !on && g.beyond:
			pt.LRActive |= bit
			p.lrSince[n-1][i] = p.now
			tripped |= bit
		case on && g.clear && p.now.Sub(p.lrSince[n-1][i]) >= secs(st.LRMinOnS):
			pt.LRActive &^= bit
			if pt.LRActive == 0 {
				pt.LRClearUs = p.now.UnixMicro()
			}
		}
	}
	if tripped != 0 {
		pt.LRTripCount += int32(bits.OnesCount32(uint32(tripped)))
		pt.LRTripUs, pt.LRTripBits, pt.LRTripValue = r.TimeUs, tripped, v
	}
}

// lrEvaluable reports whether a reading may be judged against the limits.
func (p *PLC) lrEvaluable(b *bankRT, r *contract.Reading) bool {
	if !r.Valid || r.Point < 1 || b.route != 0 || !p.hazOK() || !p.in.Room.SamplePumpPermit {
		return false
	}
	if b.state != contract.StateSampling && b.state != contract.StateHolding {
		return false // trip, inhibit, restart purge/stabilise, calibration, bag, GC, manual
	}
	for s := range int32(contract.MaxAnalysersPerBank) {
		ai := p.hw.slotAnalyser(b.num, s+1)
		if ai < 0 || p.tags.Analyser[ai].Inhibited {
			continue // not fitted, or out of service (the bank runs on the other)
		}
		if !r.AnalyserOK[s] {
			return false // an in-service analyser faulted during the window
		}
	}
	return true
}

// lastResortStatus runs every scan: limits no longer applying are dropped,
// and the system flags and beacon follow the latches.
func (p *PLC) lastResortStatus() {
	active := false
	for i := range p.tags.Point {
		pt := &p.tags.Point[i]
		if pt.LRActive == 0 {
			continue
		}
		if keep := pt.LRActive & p.tags.ParamActive.LRApplies(int32(i+1)); keep != pt.LRActive {
			pt.LRActive = keep
			if keep == 0 {
				pt.LRClearUs = p.now.UnixMicro()
				continue
			}
		}
		active = true
	}
	s := &p.tags.System
	s.LRAnyActive = active
	s.ServerAlarmingLost = !s.AppHeartbeatOK
	p.setDev(p.dev.beacon, active)
}

// siteInterface publishes TBS_SiteIF for the site PLC.
func (p *PLC) siteInterface() {
	s := &p.tags.System
	f := &p.tags.SiteIF
	f.Heartbeat, f.ServerAlarmingLost, f.LRAnyActive = s.Heartbeat, s.ServerAlarmingLost, s.LRAnyActive
	for i := range p.tags.Point {
		f.LRActive[i] = p.tags.Point[i].LRActive
	}
}

// cmdClearLastResort clears latched limits on one point (or all, Point 0)
// from the HMI. A limit still exceeded trips again at its next reading.
func (p *PLC) cmdClearLastResort(c contract.Cmd) (contract.CmdResult, int32) {
	if c.Point < 0 || c.Point > contract.MaxPoints || c.Point > 0 && p.hw.Topology.PointBank[c.Point-1] == 0 {
		return rejTarget, reasonNone
	}
	for i := range p.tags.Point {
		if c.Point != 0 && int32(i+1) != c.Point {
			continue
		}
		if pt := &p.tags.Point[i]; pt.LRActive != 0 {
			pt.LRActive = 0
			pt.LRClearUs = p.now.UnixMicro()
		}
	}
	p.lastResortStatus()
	return ok, reasonNone
}
