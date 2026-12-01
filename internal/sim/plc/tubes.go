package plc

import (
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// tubeRT is one tube's fault-detection state.
type tubeRT struct {
	code contract.TubeFaultCode // condition currently being timed
	t    time.Duration
}

// classifyTube maps a tube's flow and vacuum onto a fault condition:
//
//   - vacuum above band: the pump is pulling against a restriction → Blocked;
//   - vacuum below band, or flow above band: air getting in → Leak;
//   - flow below band with vacuum in band → LowFlow.
func classifyTube(flow, vac float32, pp *contract.PointParams) contract.TubeFaultCode {
	switch {
	case vac > pp.PurgeVacMaxKPa:
		return contract.TubeFaultBlocked
	case vac < pp.PurgeVacMinKPa || flow > pp.PurgeFlowMaxLpm:
		return contract.TubeFaultLeak
	case flow < pp.PurgeFlowMinLpm:
		return contract.TubeFaultLowFlow
	}
	return contract.TubeFaultNone
}

// tubeFaults checks every enabled tube on every scan, independent of the
// sampling cycle (PLAN.md §7.2). A tube is only judged while the pump
// pulling it (sample pump if selected, otherwise purge pump) is running, so
// trips, inhibits and pump stops never produce tube faults. Faults latch
// until ResetTubeFault.
func (p *PLC) tubeFaults() {
	for n := range p.tube {
		bank := p.hw.Topology.PointBank[n]
		pp := &p.tags.ParamActive.Point[n]
		rt := &p.tube[n]
		if bank == 0 || !pp.Enabled {
			*rt = tubeRT{}
			continue
		}
		var running bool
		if p.devCmd(p.dev.pointValve[n]) {
			d := &p.dev.bank[bank-1]
			running = p.devOn(d.samplePump) && p.devOn(d.sampleInlet)
		} else {
			running = p.devOn(p.dev.purgeFor[n])
		}
		if !running {
			*rt = tubeRT{}
			continue
		}
		code := classifyTube(p.in.PurgeFlowLpm[n], p.in.PurgeVacuumKPa[n], pp)
		if code != rt.code {
			*rt = tubeRT{code: code}
		}
		if code == contract.TubeFaultNone {
			continue
		}
		rt.t += p.dt
		pt := &p.tags.Point[n]
		if rt.t >= secs(pp.TubeFaultDelayS) && !pt.TubeFault {
			pt.TubeFault = true
			pt.TubeFaultCode = int32(code)
		}
	}
}
