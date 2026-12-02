package plc

import (
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// lrRig: one bank of two points; point 1 has every last-resort limit
// (CO ≥ 100 ppm, CH4 ≥ 2 %, O2 ≤ 18 %), hysteresis 10 ppm / 0.1 % / 0.3 %,
// minimum on-time 60 s; the beacon is fitted. Each point is read every 40 s.
func lrRig(t *testing.T, mutate func(*contract.Params)) *rig {
	r := newRig(t, 1, 2, true, func(p *contract.Params) {
		pt := &p.Point[0]
		pt.LREnabled, pt.LRApply = true, contract.AllLRGases
		pt.LRCOHiHiPpm, pt.LRCH4HiHiPct, pt.LRO2LoLoPct = 100, 2, 18
		p.Site = contract.SiteParams{Options: contract.SiteOptionLRBeacon, LRHystCOPpm: 10, LRHystCH4Pct: 0.1, LRHystO2Pct: 0.3, LRMinOnS: 60}
		if mutate != nil {
			mutate(p)
		}
	})
	r.app()
	r.setGas(1, contract.Gases{COPpm: 5, O2Pct: 20.9})
	return r
}

func (r *rig) setGas(point int, g contract.Gases) { r.gas[point-1] = &g }

func TestLastResortTripsLatchesAndClears(t *testing.T) {
	r := lrRig(t, nil)
	r.run(2 * time.Minute)
	if tg := r.tags(); tg.Point[0].LRActive != 0 || tg.System.LRAnyActive || tg.Point[0].LRTripCount != 0 {
		t.Fatalf("tripped on clean air: %+v", tg.Point[0])
	}
	r.setGas(1, contract.Gases{COPpm: 120, O2Pct: 20.9})
	r.runUntil(time.Minute, "CO trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	tg := r.tags()
	pt := tg.Point[0]
	if pt.LRActive != contract.LRCO || pt.LRTripBits != contract.LRCO || pt.LRTripCount != 1 || pt.LRTripValue.COPpm != 120 || pt.LRTripUs == 0 {
		t.Errorf("point after trip: %+v", pt)
	}
	beacon := contract.DeviceLRBeaconNumber - 1
	if !tg.System.LRAnyActive || tg.SiteIF.LRActive[0] != contract.LRCO || !tg.SiteIF.LRAnyActive || !tg.Device[beacon].Cmd || !r.out.Device[beacon] {
		t.Errorf("flags: system %v, site IF %+v, beacon %v", tg.System.LRAnyActive, tg.SiteIF, tg.Device[beacon].Cmd)
	}
	if tg.Device[beacon].Kind != int32(contract.DeviceLRBeacon) || tg.Device[beacon].Bank != 0 {
		t.Errorf("beacon device %+v", tg.Device[beacon])
	}

	// Below the limit but inside the hysteresis: stays latched.
	r.setGas(1, contract.Gases{COPpm: 95, O2Pct: 20.9})
	r.run(3 * time.Minute)
	if r.tags().Point[0].LRActive == 0 {
		t.Fatal("cleared inside the hysteresis")
	}
	// Clear by the hysteresis: the next reading of point 1 clears it.
	r.setGas(1, contract.Gases{COPpm: 80, O2Pct: 20.9})
	r.runUntil(time.Minute, "clear", func(tg Tags) bool { return tg.Point[0].LRActive == 0 })
	if tg := r.tags(); tg.System.LRAnyActive || tg.Device[beacon].Cmd || tg.Point[0].LRClearUs == 0 || tg.Point[0].LRTripCount != 1 {
		t.Errorf("after clear: %+v, any %v", tg.Point[0], tg.System.LRAnyActive)
	}

	// O2 low-low and CH4 high-high together count as two trips.
	r.setGas(1, contract.Gases{COPpm: 5, CH4Pct: 2.5, O2Pct: 17.5})
	r.runUntil(time.Minute, "CH4 and O2 trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	if pt := r.tags().Point[0]; pt.LRActive != contract.LRCH4|contract.LRO2 || pt.LRTripCount != 3 {
		t.Errorf("CH4 + O2: %+v", pt)
	}
}

func TestLastResortMinimumOnTime(t *testing.T) {
	r := lrRig(t, func(p *contract.Params) { p.Site.LRMinOnS = 300 })
	r.setGas(1, contract.Gases{COPpm: 150, O2Pct: 20.9})
	r.runUntil(time.Minute, "trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	r.setGas(1, contract.Gases{COPpm: 5, O2Pct: 20.9})
	r.run(4 * time.Minute) // several clean readings, still inside the 5 min
	if r.tags().Point[0].LRActive == 0 {
		t.Fatal("cleared before the minimum on-time")
	}
	r.run(2 * time.Minute)
	if r.tags().Point[0].LRActive != 0 {
		t.Fatal("not cleared after the minimum on-time")
	}
}

// Limits are judged only on readings that can be trusted.
func TestLastResortNotJudged(t *testing.T) {
	high := contract.Gases{COPpm: 500, CH4Pct: 5, O2Pct: 15}
	high0 := high
	for _, c := range []struct {
		name  string
		setup func(r *rig)
	}{
		{"analyser fault", func(r *rig) { r.analyserNG[1] = true }},
		{"pump inhibited", func(r *rig) { r.room.SamplePumpPermit = false }},
		{"room trip", func(r *rig) { r.room.HazPowerOK = false }},
		{"calibration route", func(r *rig) {
			r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1, Arg: float32(contract.CalGasSpanCO)}), contract.ResultOK, 0)
			// The route ends with the 120 s manual timeout; judge only while it holds.
			r.gas[0] = &high
			r.run(110 * time.Second)
			if pt := r.tags().Point[0]; pt.LRTripCount != 0 {
				r.t.Errorf("judged during a cal route: %+v", pt)
			}
			r.gas[0] = &contract.Gases{COPpm: 5, O2Pct: 20.9}
			high = contract.Gases{COPpm: 5, O2Pct: 20.9}
		}},
		{"limits off for the point", func(r *rig) {
			prm := r.tags().ParamActive
			prm.Point[0].LREnabled = false
			r.p.WriteParamStage(prm)
			r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
		}},
		{"gas not in the class", func(r *rig) {
			prm := r.tags().ParamActive
			prm.Point[0].LRApply = contract.LRCO
			r.p.WriteParamStage(prm)
			r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
			high.COPpm = 50
		}},
	} {
		high = high0
		t.Run(c.name, func(t *testing.T) {
			r := lrRig(t, nil)
			r.run(10 * time.Second)
			c.setup(r)
			r.setGas(1, high)
			r.run(5 * time.Minute)
			if pt := r.tags().Point[0]; pt.LRActive != 0 || pt.LRTripCount != 0 {
				t.Errorf("tripped: %+v", pt)
			}
		})
	}
	// A cold start's restart purge: nothing is read, nothing judged.
	r := newRig(t, 1, 2, false, func(p *contract.Params) {
		p.Point[0].LREnabled, p.Point[0].LRApply, p.Point[0].LRCOHiHiPpm = true, contract.LRCO, 100
	})
	r.app()
	r.setGas(1, high)
	r.run(50 * time.Second) // inside the 60 s restart purge
	if r.tags().Point[0].LRTripCount != 0 {
		t.Error("judged during the restart purge")
	}
}

func TestLastResortClearCommandAndParams(t *testing.T) {
	r := lrRig(t, nil)
	r.setGas(1, contract.Gases{COPpm: 150, O2Pct: 20.9})
	r.runUntil(time.Minute, "trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdClearLastResort), Point: 7}), contract.ResultRejectedTarget, 0)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdClearLastResort), Point: 1}), contract.ResultOK, 0)
	if tg := r.tags(); tg.Point[0].LRActive != 0 || tg.System.LRAnyActive {
		t.Fatal("not cleared by the command")
	}
	// Still over the limit: it trips again at its next reading.
	r.runUntil(time.Minute, "re-trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	if n := r.tags().Point[0].LRTripCount; n != 2 {
		t.Errorf("trip count %d, want 2", n)
	}
	// Point 0 clears every point.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdClearLastResort)}), contract.ResultOK, 0)
	if r.tags().System.LRAnyActive {
		t.Error("clear all left a latch")
	}
	// Turning the point's limits off drops a latch at once.
	r.runUntil(time.Minute, "re-trip", func(tg Tags) bool { return tg.Point[0].LRActive != 0 })
	prm := r.tags().ParamActive
	prm.Point[0].LREnabled = false
	r.p.WriteParamStage(prm)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
	if r.tags().Point[0].LRActive != 0 {
		t.Error("latch kept after the limits were turned off")
	}
}

// ServerAlarmingLost follows the app heartbeat, and the site PLC sees it.
func TestServerAlarmingLost(t *testing.T) {
	r := lrRig(t, nil)
	r.run(5 * time.Second)
	if tg := r.tags(); tg.System.ServerAlarmingLost || tg.SiteIF.ServerAlarmingLost {
		t.Fatal("set with the app alive")
	}
	r.beating = false
	r.run(AppHeartbeatTimeout + time.Second)
	tg := r.tags()
	if !tg.System.ServerAlarmingLost || !tg.SiteIF.ServerAlarmingLost || tg.SiteIF.Heartbeat != tg.System.Heartbeat || tg.SiteIF.Heartbeat == 0 {
		t.Errorf("app gone: system %v, site IF %+v", tg.System.ServerAlarmingLost, tg.SiteIF)
	}
	// Limits keep working without the server.
	r.setGas(1, contract.Gases{COPpm: 150, O2Pct: 20.9})
	r.runUntil(time.Minute, "trip without the app", func(tg Tags) bool { return tg.SiteIF.LRActive[0] != 0 })
	r.app()
	r.run(2 * time.Second)
	if r.tags().System.ServerAlarmingLost {
		t.Error("still lost with the app back")
	}
}
