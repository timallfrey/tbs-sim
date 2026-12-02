package plc

import (
	"testing"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/sim/simio"
)

// rig drives a PLC with a minimal fake plant: pumps follow their commands
// when powered, tubes give a configurable flow/vacuum, and each analyser
// reports CO = the number of the point its bank has selected, so tests can
// see exactly which point a reading came from.
type rig struct {
	t   *testing.T
	p   *PLC
	in  simio.Inputs
	out simio.Outputs
	now time.Time

	room       simio.Room
	flow, vac  [contract.MaxPoints]float32 // 0 = nominal
	analyserNG [contract.MaxAnalysers]bool // comms lost
	stuck      [contract.MaxDevices]bool   // feedback frozen
	beating    bool                        // app heartbeat kept alive
	hb         int32
	gas        [contract.MaxPoints]*contract.Gases // what the analysers read on a point (nil: CO = point number)
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testParams: banks × points, two analysers per bank, every option except
// the crossover, one purge pump per bank, and short timings so tests run
// quickly in sim time. The PLC derives its hardware from this block.
func testParams(banks, points int) contract.Params {
	p := contract.Params{ConfigVersion: 1}
	for b := range banks {
		p.Bank[b] = contract.BankParams{
			FlushS: 10, StabiliseS: 5, ReadWindowS: 5, RestartPurgeS: 60, RestartStabiliseS: 10,
			ManualTimeoutS: 120, SampleFlowMinLpm: 1, SampleFlowDelayS: 5,
			Fitted: true, AnalyserFitted: [contract.MaxAnalysersPerBank]bool{true, true},
			Options: contract.AllOptions &^ contract.OptionCrossover, PurgePumps: 1,
		}
		for i := range points {
			p.Point[b*points+i] = contract.PointParams{
				Enabled: true, SeqOrder: int32(i + 1), Priority: 1,
				PurgeFlowMinLpm: 0.5, PurgeFlowMaxLpm: 5, PurgeVacMinKPa: 5, PurgeVacMaxKPa: 80, TubeFaultDelayS: 10,
				Fitted: true, Bank: int32(b + 1), PurgeGroup: 1,
			}
		}
	}
	return p
}

// dev returns the device index of a kind (and cal gas) in a bank.
func (r *rig) dev(bank int32, kind contract.DeviceKind, gas contract.CalGas) int {
	for i, d := range r.p.hw.Devices {
		if d.Bank == bank && d.Kind == kind && d.Gas == gas {
			return i
		}
	}
	r.t.Fatalf("no %v in bank %d", kind, bank)
	return -1
}

func newRig(t *testing.T, banks, points int, warm bool, mutate func(*contract.Params)) *rig {
	t.Helper()
	prm := testParams(banks, points)
	if mutate != nil {
		mutate(&prm)
	}
	p := New(&prm, warm)
	r := &rig{t: t, now: t0, p: p}
	r.room = simio.Room{HazPowerOK: true, SamplePumpPermit: true, FanOK: true, HazVoltagePresent: true}
	return r
}

func (r *rig) plant() {
	in, out := &r.in, &r.out
	in.Room = r.room
	haz := r.room.HazPowerOK && r.room.HazVoltagePresent
	var selected [contract.MaxBanks]int32
	var sampleOn, purgeOn [contract.MaxBanks]bool
	for i, d := range r.p.hw.Devices {
		if d.Kind == contract.DeviceNone || r.stuck[i] {
			continue
		}
		on := haz && out.Device[i]
		if d.Kind == contract.DeviceSamplePump {
			on = on && r.room.SamplePumpPermit
		}
		in.DeviceFb[i] = on
	}
	for i, d := range r.p.hw.Devices {
		switch d.Kind {
		case contract.DeviceSamplePump:
			sampleOn[d.Bank-1] = in.DeviceFb[i]
		case contract.DevicePurgePump:
			purgeOn[d.Bank-1] = in.DeviceFb[i]
		}
	}
	for n, bank := range r.p.hw.Topology.PointBank {
		if bank == 0 {
			continue
		}
		running := purgeOn[bank-1]
		if out.Device[r.p.dev.pointValve[n]] {
			running = sampleOn[bank-1]
			selected[bank-1] = int32(n + 1)
		}
		in.PurgeFlowLpm[n], in.PurgeVacuumKPa[n] = 0, 0
		if running {
			in.PurgeFlowLpm[n], in.PurgeVacuumKPa[n] = 2, 30
			if r.flow[n] != 0 {
				in.PurgeFlowLpm[n] = r.flow[n]
			}
			if r.vac[n] != 0 {
				in.PurgeVacuumKPa[n] = r.vac[n]
			}
		}
	}
	for b := range contract.MaxBanks {
		in.SampleFlowLpm[b] = 0
		if sampleOn[b] && selected[b] != 0 {
			in.SampleFlowLpm[b] = 2
		}
	}
	for i, a := range r.p.hw.Analysers {
		if !a.Fitted {
			continue
		}
		in.Analyser[i] = simio.AnalyserIn{CommsOK: haz && !r.analyserNG[i]}
		if in.Analyser[i].CommsOK {
			in.Analyser[i].Values = contract.Gases{COPpm: float32(selected[a.Bank-1]), O2Pct: 20.9}
			if n := selected[a.Bank-1]; n > 0 && r.gas[n-1] != nil {
				in.Analyser[i].Values = *r.gas[n-1]
			}
		}
	}
}

// app keeps an app heartbeat going from now on (one beat per scan).
func (r *rig) app() { r.beating = true }

func (r *rig) run(d time.Duration) {
	for end := r.now.Add(d); r.now.Before(end); r.now = r.now.Add(ScanPeriod) {
		if r.beating {
			r.hb++
			r.p.WriteAppHeartbeat(r.hb)
		}
		r.plant()
		r.p.Scan(r.now, ScanPeriod, &r.in, &r.out)
	}
}

// runUntil runs until cond holds, failing after max.
func (r *rig) runUntil(max time.Duration, what string, cond func(Tags) bool) {
	r.t.Helper()
	for end := r.now.Add(max); r.now.Before(end); {
		r.run(ScanPeriod)
		if cond(r.p.Snapshot()) {
			return
		}
	}
	r.t.Fatalf("timed out after %v waiting for %s", max, what)
}

func (r *rig) tags() Tags { return r.p.Snapshot() }

var cmdSeq int32

func (r *rig) cmd(c contract.Cmd) contract.CmdAck {
	r.t.Helper()
	cmdSeq++
	c.Seq = cmdSeq
	r.p.WriteCmd(c)
	r.run(ScanPeriod)
	ack := r.tags().CmdAck
	if ack.Seq != c.Seq {
		r.t.Fatalf("command %v not acknowledged", contract.CmdCode(c.Code))
	}
	return ack
}

func (r *rig) wantAck(ack contract.CmdAck, res contract.CmdResult, reason int32) {
	r.t.Helper()
	if contract.CmdResult(ack.Result) != res || ack.Reason != reason {
		r.t.Errorf("ack = %v/%d, want %v/%d", contract.CmdResult(ack.Result), ack.Reason, res, reason)
	}
}

// readings collects every published reading for bank b over d.
func (r *rig) readings(b int, d time.Duration) []contract.Reading {
	var out []contract.Reading
	last := r.tags().Bank[b].Result.Seq
	for end := r.now.Add(d); r.now.Before(end); {
		r.run(ScanPeriod)
		if res := r.tags().Bank[b].Result; res.Seq != last {
			out = append(out, res)
			last = res.Seq
		}
	}
	return out
}

func points(rs []contract.Reading) []int32 {
	var ps []int32
	for _, r := range rs {
		ps = append(ps, r.Point)
	}
	return ps
}

func equal(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

const dwell = 20 * time.Second // testParams: flush 10 + stabilise 5 + read 5

func TestWarmStartSequencesBothBanks(t *testing.T) {
	r := newRig(t, 2, 4, true, nil)
	// Collect bank 2 readings while bank 1 runs too (they're independent).
	rs := r.readings(1, 8*dwell+time.Second)
	if want := []int32{5, 6, 7, 8, 5, 6, 7, 8}; !equal(points(rs), want) {
		t.Fatalf("bank 2 sampled %v, want %v", points(rs), want)
	}
	for _, res := range rs {
		if !res.Valid || !res.AnalyserOK[0] || !res.AnalyserOK[1] {
			t.Errorf("reading %+v should be valid from both analysers", res)
		}
		if res.Avg[0].COPpm != float32(res.Point) {
			t.Errorf("reading for point %d has CO %v: values from the wrong point", res.Point, res.Avg[0].COPpm)
		}
	}
	tg := r.tags()
	if tg.Bank[0].CycleCount < 1 || tg.Bank[1].CycleCount < 1 {
		t.Errorf("cycle counts %d/%d, want ≥ 1", tg.Bank[0].CycleCount, tg.Bank[1].CycleCount)
	}
	if tg.Point[0].LastSampledUs == 0 || tg.Point[7].LastSampledUs == 0 {
		t.Error("LastSampledUs not set")
	}
	if tg.Bank[0].FaultWord != 0 || tg.Bank[1].FaultWord != 0 {
		t.Errorf("unexpected faults %b %b", tg.Bank[0].FaultWord, tg.Bank[1].FaultWord)
	}
	if tg.System.Heartbeat < 150 {
		t.Errorf("heartbeat %d after ~161 s", tg.System.Heartbeat)
	}
}

func TestSequencerPriorityAndDisabled(t *testing.T) {
	r := newRig(t, 1, 6, true, func(p *contract.Params) {
		p.Point[0].Priority = 3 // point 1: also every 3rd slot
		p.Point[3].Enabled = false
	})
	rs := r.readings(0, 12*dwell+2*time.Second)
	// Point 1 is due at once, then every 3rd slot, and is not also visited
	// in the base order (2, 3, 5, 6); disabled point 4 is skipped.
	want := []int32{1, 2, 3, 1, 5, 6, 1, 2, 3, 1, 5, 6}
	if !equal(points(rs), want) {
		t.Errorf("sampled %v, want %v", points(rs), want)
	}
	for _, res := range rs {
		if res.Point == 4 {
			t.Error("disabled point 4 was sampled")
		}
	}
}

func TestOnlyPriorityPoints(t *testing.T) {
	r := newRig(t, 1, 3, true, func(p *contract.Params) {
		p.Point[0].Priority, p.Point[1].Priority, p.Point[2].Priority = 2, 3, 4
	})
	rs := r.readings(0, 9*dwell+time.Second)
	n := map[int32]int{}
	for i, res := range rs {
		n[res.Point]++
		if i > 0 && rs[i-1].Point == res.Point {
			t.Errorf("point %d sampled twice in a row: %v", res.Point, points(rs))
		}
	}
	if len(rs) != 9 || n[1] < n[3] {
		t.Errorf("sampled %v; want 9 slots with point 1 (N=2) most often", points(rs))
	}
}

func TestNextPointsPreview(t *testing.T) {
	r := newRig(t, 1, 5, true, nil)
	r.run(time.Second)
	tg := r.tags()
	if tg.Bank[0].CurrentPoint != 1 || tg.Bank[0].NextPoints != [3]int32{2, 3, 4} {
		t.Errorf("current %d next %v, want 1 [2 3 4]", tg.Bank[0].CurrentPoint, tg.Bank[0].NextPoints)
	}
}

func TestSampleNowThenSequenceResumes(t *testing.T) {
	r := newRig(t, 1, 6, true, nil)
	r.run(dwell + time.Second) // point 1 done, on point 2
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSampleNow), Bank: 1, Point: 5}), contract.ResultOK, 0)
	rs := r.readings(0, 3*dwell+time.Second)
	if want := []int32{5, 3, 4}; !equal(points(rs), want) {
		t.Errorf("after SampleNow(5) sampled %v, want %v", points(rs), want)
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSampleNow), Bank: 1, Point: 9}), contract.ResultRejectedTarget, 0)
}

func TestHoldAndResume(t *testing.T) {
	r := newRig(t, 1, 4, true, nil)
	r.run(time.Second)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdHoldPoint), Bank: 1}), contract.ResultOK, 0)
	rs := r.readings(0, dwell+3*5*time.Second)
	for _, res := range rs {
		if res.Point != 1 {
			t.Fatalf("held on point 1 but read %v", points(rs))
		}
	}
	if len(rs) < 3 {
		t.Errorf("holding should keep publishing read windows, got %d", len(rs))
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdResume), Bank: 1}), contract.ResultOK, 0)
	rs = r.readings(0, dwell+5*time.Second)
	if len(rs) == 0 || rs[len(rs)-1].Point != 2 {
		t.Errorf("after resume sampled %v, want to reach point 2", points(rs))
	}
}

func TestHazTripAndRestart(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.run(dwell)
	r.room.HazPowerOK, r.room.HazVoltagePresent = false, false
	r.run(time.Minute) // longer than every fault delay
	tg := r.tags()
	if s := contract.BankState(tg.Bank[0].State); s != contract.StateHazTrip {
		t.Fatalf("state %v, want HazTrip", s)
	}
	if tg.Bank[0].FaultWord != 0 {
		t.Errorf("trip must not raise bank faults, got %b", tg.Bank[0].FaultWord)
	}
	for n := range 3 {
		if tg.Point[n].TubeFault {
			t.Errorf("trip raised a tube fault on point %d", n+1)
		}
	}
	if r.out.Device[r.dev(1, contract.DevicePurgePump, 0)] || r.out.Device[r.dev(1, contract.DeviceSamplePump, 0)] {
		t.Error("outputs should be de-energised in a trip")
	}

	r.room.HazPowerOK, r.room.HazVoltagePresent = true, true
	r.run(ScanPeriod)
	if s := contract.BankState(r.tags().Bank[0].State); s != contract.StateRestartPurge {
		t.Fatalf("state %v after reset, want RestartPurge", s)
	}
	r.run(60 * time.Second) // RestartPurgeS
	if s := contract.BankState(r.tags().Bank[0].State); s != contract.StateRestartStabilise {
		t.Fatalf("state %v, want RestartStabilise", s)
	}
	r.run(10*time.Second + ScanPeriod) // RestartStabiliseS
	tg = r.tags()
	if s := contract.BankState(tg.Bank[0].State); s != contract.StateSampling || tg.Bank[0].CurrentPoint == 0 {
		t.Fatalf("state %v point %d, want Sampling with a point", s, tg.Bank[0].CurrentPoint)
	}
	if tg.Bank[0].FaultWord != 0 {
		t.Errorf("faults after restart: %b", tg.Bank[0].FaultWord)
	}
}

func TestPumpInhibited(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.run(dwell + 12*time.Second) // on point 2, flushing
	r.room.SamplePumpPermit = false
	seq := r.tags().Bank[0].Result.Seq
	r.run(time.Minute)
	tg := r.tags()
	if s := contract.BankState(tg.Bank[0].State); s != contract.StatePumpInhibited {
		t.Fatalf("state %v, want PumpInhibited", s)
	}
	if tg.Bank[0].Result.Seq != seq {
		t.Error("readings published while inhibited")
	}
	if tg.Bank[0].FaultWord != 0 || tg.Point[1].TubeFault {
		t.Errorf("inhibit raised faults: bank %b, tube %v", tg.Bank[0].FaultWord, tg.Point[1].TubeFault)
	}
	r.room.SamplePumpPermit = true
	rs := r.readings(0, dwell+time.Second)
	if len(rs) != 1 || rs[0].Point != 2 || !rs[0].Valid {
		t.Errorf("after inhibit got %+v, want a fresh valid reading of point 2", rs)
	}
}

func TestTubeFaultLatchAndReset(t *testing.T) {
	r := newRig(t, 1, 4, true, nil)
	r.vac[2] = 95 // point 3 blocked
	r.flow[2] = 0.1
	r.run(15 * time.Second)
	tg := r.tags()
	if !tg.Point[2].TubeFault || contract.TubeFaultCode(tg.Point[2].TubeFaultCode) != contract.TubeFaultBlocked {
		t.Fatalf("point 3 fault %v code %v, want Blocked", tg.Point[2].TubeFault, contract.TubeFaultCode(tg.Point[2].TubeFaultCode))
	}
	r.vac[2], r.flow[2] = 0, 0
	r.run(time.Minute)
	if !r.tags().Point[2].TubeFault {
		t.Error("tube fault should stay latched")
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdResetTubeFault), Point: 3}), contract.ResultOK, 0)
	if r.tags().Point[2].TubeFault {
		t.Error("reset did not clear")
	}

	for _, tc := range []struct {
		flow, vac float32
		want      contract.TubeFaultCode
	}{{2, 2, contract.TubeFaultLeak}, {8, 30, contract.TubeFaultLeak}, {0.2, 30, contract.TubeFaultLowFlow}, {2, 30, contract.TubeFaultNone}} {
		pp := testParams(1, 3).Point[0]
		if got := classifyTube(tc.flow, tc.vac, &pp); got != tc.want {
			t.Errorf("classify(%v, %v) = %v, want %v", tc.flow, tc.vac, got, tc.want)
		}
	}
}

func TestAnalyserFaultDegradesBank(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.analyserNG[0] = true // slot 1 (low range) comms lost
	rs := r.readings(0, 2*dwell+time.Second)
	tg := r.tags()
	if tg.Bank[0].FaultWord != contract.BankFaultAnalyser {
		t.Errorf("fault word %b, want Analyser only", tg.Bank[0].FaultWord)
	}
	for _, res := range rs {
		if !res.Valid || res.AnalyserOK[0] || !res.AnalyserOK[1] {
			t.Errorf("reading %+v: want valid from slot 2 only", res)
		}
	}
	r.analyserNG[1] = true
	rs = r.readings(0, dwell+time.Second)
	if tg := r.tags(); tg.Bank[0].FaultWord&contract.BankFaultNoAnalyser == 0 {
		t.Errorf("fault word %b, want NoAnalyser", tg.Bank[0].FaultWord)
	}
	for _, res := range rs {
		if res.Valid {
			t.Errorf("reading with no analysers marked valid: %+v", res)
		}
	}
}

func TestHandshake(t *testing.T) {
	prm := testParams(1, 3)
	p := New(&prm, true)
	// A command left in the tag from before a restart must not run.
	p.WriteCmd(contract.Cmd{Seq: 41, Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeStopped)})
	r := &rig{t: t, now: t0, p: p, room: simio.Room{HazPowerOK: true, SamplePumpPermit: true, HazVoltagePresent: true}}
	r.run(time.Second)
	tg := r.tags()
	if tg.CmdAck != (contract.CmdAck{Seq: 41, Result: int32(contract.ResultRejectedMode), Reason: contract.ReasonNotRunning}) ||
		contract.BankMode(tg.Bank[0].Mode) != contract.ModeAuto {
		t.Fatalf("stale command: ack %+v mode %v; want rejected NotRunning and no action", tg.CmdAck, contract.BankMode(tg.Bank[0].Mode))
	}

	// Same Seq written again is not re-executed.
	p.WriteCmd(contract.Cmd{Seq: 42, Code: int32(contract.CmdHoldPoint), Bank: 1})
	r.run(ScanPeriod)
	p.WriteCmd(contract.Cmd{Seq: 42, Code: int32(contract.CmdResume), Bank: 1})
	r.run(ScanPeriod)
	if s := contract.BankState(r.tags().Bank[0].State); s != contract.StateHolding {
		t.Errorf("duplicate Seq executed: state %v", s)
	}

	cmdSeq = 100
	r.wantAck(r.cmd(contract.Cmd{Code: 99, Bank: 1}), contract.ResultRejectedCode, 0)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1, Arg: 0}), contract.ResultRejectedRange, 0)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 3}), contract.ResultRejectedTarget, 0)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: 1.5}), contract.ResultRejectedRange, 0)
}

func TestManualMode(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.run(time.Second)
	setManual := contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeManual)}
	r.wantAck(r.cmd(setManual), contract.ResultRejectedPermissive, contract.ReasonNoAppHeartbeat)

	// Keep an app heartbeat going.
	hb := int32(0)
	beat := func(d time.Duration) {
		for end := r.now.Add(d); r.now.Before(end); {
			hb++
			r.p.WriteAppHeartbeat(hb)
			r.run(time.Second)
		}
	}
	beat(2 * time.Second)
	r.wantAck(r.cmd(setManual), contract.ResultOK, 0)
	if s := contract.BankState(r.tags().Bank[0].State); s != contract.StateManual {
		t.Fatalf("state %v, want Manual", s)
	}

	// Find bank 1's bag valve and open it.
	var bag int32
	for i, d := range r.tags().Device {
		if contract.DeviceKind(d.Kind) == contract.DeviceBagValve && d.Bank == 1 {
			bag = int32(i + 1)
		}
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetDevice), Device: bag, Arg: 1}), contract.ResultOK, 0)
	if !r.out.Device[bag-1] || !r.tags().Device[bag-1].ManualOverride {
		t.Error("SetDevice did not open the bag valve")
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetDevice), Device: bag, Arg: 2}), contract.ResultRejectedRange, 0)

	// Auto-return when the manual timeout (120 s) expires.
	beat(121 * time.Second)
	tg := r.tags()
	if contract.BankMode(tg.Bank[0].Mode) != contract.ModeAuto || contract.BankState(tg.Bank[0].State) != contract.StateSampling {
		t.Errorf("after timeout mode %v state %v, want Auto/Sampling",
			contract.BankMode(tg.Bank[0].Mode), contract.BankState(tg.Bank[0].State))
	}
	if r.out.Device[bag-1] {
		t.Error("bag valve left open after auto-return")
	}

	// Auto-return on app heartbeat loss, with restart purge if purge was stopped.
	r.wantAck(r.cmd(setManual), contract.ResultOK, 0)
	var purge int32
	for i, d := range r.tags().Device {
		if contract.DeviceKind(d.Kind) == contract.DevicePurgePump && d.Bank == 1 {
			purge = int32(i + 1)
		}
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetDevice), Device: purge, Arg: 0}), contract.ResultOK, 0)
	r.run(AppHeartbeatTimeout + time.Second) // no beats
	tg = r.tags()
	if tg.System.AppHeartbeatOK || contract.BankState(tg.Bank[0].State) != contract.StateRestartPurge {
		t.Errorf("heartbeat OK %v state %v, want false/RestartPurge", tg.System.AppHeartbeatOK, contract.BankState(tg.Bank[0].State))
	}
}

func TestWriteParams(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.run(time.Second) // point 1 selected, timings latched
	stage := r.tags().ParamActive
	stage.ConfigVersion = 2
	stage.Bank[0].FlushS = 0 // invalid
	r.p.WriteParamStage(stage)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultRejectedParams, 1)
	if r.tags().System.ConfigVersion != 1 {
		t.Error("rejected block was applied")
	}

	stage.Bank[0].FlushS = 30
	r.p.WriteParamStage(stage)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
	tg := r.tags()
	if tg.System.ConfigVersion != 2 || tg.System.ConfigChecksum != stage.Checksum() {
		t.Errorf("active version %d checksum %x, want 2 %x", tg.System.ConfigVersion, tg.System.ConfigChecksum, stage.Checksum())
	}
	// Point 1 keeps its latched 10 s flush; point 2 gets 30 s.
	rs := r.readings(0, 2*dwell+20*time.Second+time.Second)
	if len(rs) != 2 {
		t.Fatalf("got readings for %v", points(rs))
	}
	if gap := time.Duration(rs[1].TimeUs-rs[0].TimeUs) * time.Microsecond; gap < 40*time.Second {
		t.Errorf("point 2 dwell %v, want 40 s with the new flush time", gap)
	}
}

func TestColdStartOnDefaults(t *testing.T) {
	bad := testParams(2, 3)
	bad.Point[0].SeqOrder = 9
	p := New(&bad, false)
	tg := p.Snapshot()
	if !tg.System.RunningDefaults || tg.ParamActive.ConfigVersion != 0 {
		t.Error("invalid retained params should give RunningDefaults")
	}
	if !tg.ParamActive.Point[5].Enabled || tg.ParamActive.Point[5].SeqOrder != 3 {
		t.Errorf("default point 6 = %+v, want enabled, SeqOrder 3", tg.ParamActive.Point[5])
	}
	r := &rig{t: t, now: t0, p: p, room: simio.Room{HazPowerOK: true, SamplePumpPermit: true, HazVoltagePresent: true}}
	r.run(time.Second)
	if s := contract.BankState(r.tags().Bank[1].State); s != contract.StateRestartPurge {
		t.Errorf("cold start state %v, want RestartPurge", s)
	}
}

func TestPowerCycleColdStart(t *testing.T) {
	r := newRig(t, 1, 3, true, func(p *contract.Params) { p.ConfigVersion = 7 })
	r.run(dwell)
	hb := r.tags().System.Heartbeat
	r.p.PowerOff()
	r.run(time.Minute)
	if got := r.tags().System.Heartbeat; got != hb {
		t.Errorf("heartbeat moved while powered off: %d → %d", hb, got)
	}
	if r.out.Device[r.dev(1, contract.DevicePurgePump, 0)] || r.out.Device[r.dev(1, contract.DeviceSamplePump, 0)] {
		t.Error("outputs on while powered off")
	}
	r.p.PowerOn()
	r.run(2 * time.Second)
	tg := r.tags()
	if s := contract.BankState(tg.Bank[0].State); s != contract.StateRestartPurge {
		t.Errorf("after power on: %v, want RestartPurge (tubes stagnant)", s)
	}
	if tg.System.ConfigVersion != 7 || tg.System.RunningDefaults {
		t.Errorf("retained parameters lost: v%d defaults %v", tg.System.ConfigVersion, tg.System.RunningDefaults)
	}
	if tg.System.Heartbeat <= hb {
		t.Error("heartbeat not running after power on")
	}
}

// on reports whether the bank-1 device of a kind (and gas) is energised.
func (r *rig) on(kind contract.DeviceKind, gas contract.CalGas) bool {
	return r.out.Device[r.dev(1, kind, gas)]
}

func (r *rig) beatFor(d time.Duration) {
	for end := r.now.Add(d); r.now.Before(end); {
		r.p.WriteAppHeartbeat(int32(r.now.Unix()))
		r.run(time.Second)
	}
}

func TestRoutesInAuto(t *testing.T) {
	r := newRig(t, 1, 4, true, nil)
	r.run(dwell + time.Second) // on point 2
	cal := func(g contract.CalGas) contract.CmdAck {
		return r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1, Arg: float32(g)})
	}
	r.wantAck(cal(contract.CalGasSpanCH4), contract.ResultOK, 0)
	r.run(time.Second)
	tg := r.tags()
	if contract.BankState(tg.Bank[0].State) != contract.StateCalibrating || contract.RouteKind(tg.Bank[0].Route) != contract.RouteCal ||
		contract.CalGas(tg.Bank[0].RouteArg) != contract.CalGasSpanCH4 {
		t.Fatalf("cal route: state %v route %v arg %d", contract.BankState(tg.Bank[0].State), contract.RouteKind(tg.Bank[0].Route), tg.Bank[0].RouteArg)
	}
	// Cylinder gas: span valve open, sample pump off, inlet shut, no tube selected.
	if !r.on(contract.DeviceCalSpan, contract.CalGasSpanCH4) || r.on(contract.DeviceSamplePump, 0) || r.on(contract.DeviceSampleInlet, 0) ||
		r.on(contract.DeviceCalZero, contract.CalGasZero) || tg.Bank[0].CurrentPoint != 0 {
		t.Errorf("span CH4 route outputs wrong")
	}
	seq := tg.Bank[0].Result.Seq
	r.run(time.Minute)
	if r.tags().Bank[0].Result.Seq != seq {
		t.Error("readings published during a cal route")
	}
	r.wantAck(cal(contract.CalGasZero), contract.ResultRejectedMode, contract.ReasonRouteActive)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdEndRoute), Bank: 1}), contract.ResultOK, 0)
	r.run(dwell + time.Second)
	if tg = r.tags(); contract.BankState(tg.Bank[0].State) != contract.StateSampling || tg.Bank[0].Route != 0 || r.on(contract.DeviceCalSpan, contract.CalGasSpanCH4) {
		t.Errorf("after end: state %v route %d", contract.BankState(tg.Bank[0].State), tg.Bank[0].Route)
	}

	// Reference air is drawn by the sample pump through the inlet.
	r.wantAck(cal(contract.CalGasAirPumpRm), contract.ResultOK, 0)
	r.run(time.Second)
	if !r.on(contract.DeviceRefAir, contract.CalGasAirPumpRm) || !r.on(contract.DeviceSamplePump, 0) || !r.on(contract.DeviceSampleInlet, 0) {
		t.Error("air route outputs wrong")
	}
	r.cmd(contract.Cmd{Code: int32(contract.CmdEndCalRoute), Bank: 1})

	// Bag out from point 3 and the GC from point 4.
	r.run(time.Second)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdRouteBagOut), Bank: 1, Point: 3}), contract.ResultOK, 0)
	r.run(time.Second)
	if tg = r.tags(); !r.on(contract.DeviceBagOut, 0) || !tg.Point[2].Selected || contract.BankState(tg.Bank[0].State) != contract.StateBagSampling {
		t.Error("bag out route wrong")
	}
	r.cmd(contract.Cmd{Code: int32(contract.CmdEndRoute), Bank: 1})
	r.run(time.Second)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdRouteToGC), Bank: 1, Point: 9}), contract.ResultRejectedTarget, 0)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdRouteToGC), Bank: 1, Point: 4}), contract.ResultOK, 0)
	r.run(time.Second)
	if !r.on(contract.DeviceGCValve, 0) || contract.BankState(r.tags().Bank[0].State) != contract.StateGCSampling {
		t.Error("GC route wrong")
	}
	// Routes time out (manual timeout, 120 s here).
	r.run(121 * time.Second)
	if r.tags().Bank[0].Route != 0 {
		t.Error("route did not time out")
	}
}

func TestMaintenanceControlAndInterlocks(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.beatFor(2 * time.Second)
	set := func(i int, on bool) contract.CmdAck {
		arg := float32(0)
		if on {
			arg = 1
		}
		return r.cmd(contract.Cmd{Code: int32(contract.CmdSetDevice), Device: int32(i + 1), Arg: arg})
	}
	zero := r.dev(1, contract.DeviceCalZero, contract.CalGasZero)
	span := r.dev(1, contract.DeviceCalSpan, contract.CalGasSpanCO)
	pump := r.dev(1, contract.DeviceSamplePump, 0)
	inlet := r.dev(1, contract.DeviceSampleInlet, 0)

	r.wantAck(set(zero, true), contract.ResultRejectedMode, 0) // not in maintenance
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeMaintenance), User: 42}), contract.ResultOK, 0)
	if b := r.tags().Bank[0]; b.MaintUser != 42 || b.MaintSinceUs == 0 {
		t.Errorf("maintenance user %d since %d", b.MaintUser, b.MaintSinceUs)
	}
	// Bumpless takeover leaves a point valve open: close it first.
	for _, n := range []int32{1, 2, 3} {
		set(r.p.dev.pointValve[n-1], false)
	}
	set(pump, false)
	r.wantAck(set(zero, true), contract.ResultOK, 0)
	r.wantAck(set(span, true), contract.ResultRejectedPermissive, contract.ReasonInterlockSources)
	r.wantAck(set(r.p.dev.pointValve[0], true), contract.ResultRejectedPermissive, contract.ReasonInterlockSources)
	set(zero, false)
	set(inlet, false)
	r.wantAck(set(pump, true), contract.ResultRejectedPermissive, contract.ReasonNoRoute)
	set(inlet, true)
	r.wantAck(set(pump, true), contract.ResultRejectedPermissive, contract.ReasonNoRoute) // inlet open but nothing behind it
	set(r.p.dev.pointValve[0], true)
	r.wantAck(set(pump, true), contract.ResultOK, 0)

	// Inhibit: the device drops and can't be energised until returned.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetInhibit), Device: int32(zero + 1), Arg: 1}), contract.ResultOK, 0)
	set(r.p.dev.pointValve[0], false)
	set(pump, false)
	r.wantAck(set(zero, true), contract.ResultRejectedPermissive, contract.ReasonInhibited)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1, Arg: float32(contract.CalGasZero)}), contract.ResultRejectedPermissive, contract.ReasonInhibited)
	if !r.tags().Device[zero].Inhibited {
		t.Fatal("not inhibited")
	}
	// Leaving maintenance returns every device to service.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeAuto)}), contract.ResultOK, 0)
	if tg := r.tags(); tg.Device[zero].Inhibited || tg.Bank[0].MaintUser != 0 {
		t.Error("inhibit or maintenance user survived the return to Auto")
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetInhibit), Device: int32(zero + 1), Arg: 1}), contract.ResultRejectedMode, 0)
}

func TestDeviceFaultAndAnalyserInhibit(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.run(time.Second)
	cooler := r.dev(1, contract.DeviceCooler, 0)
	r.stuck[cooler] = true
	r.in.DeviceFb[cooler] = false // stuck off
	r.run(DeviceFaultDelay - time.Second)
	if r.tags().Device[cooler].Fault {
		t.Fatal("faulted before the delay")
	}
	r.run(2 * time.Second)
	tg := r.tags()
	if !tg.Device[cooler].Fault || tg.Bank[0].FaultWord&contract.BankFaultDevice == 0 {
		t.Fatalf("stuck cooler: fault %v, bank faults %b", tg.Device[cooler].Fault, tg.Bank[0].FaultWord)
	}
	// A trip explains every mismatch.
	r.room.HazPowerOK, r.room.HazVoltagePresent = false, false
	r.run(10 * time.Second)
	if tg = r.tags(); tg.Device[cooler].Fault || tg.Bank[0].FaultWord != 0 {
		t.Errorf("faults during a trip: %v %b", tg.Device[cooler].Fault, tg.Bank[0].FaultWord)
	}
	r.room.HazPowerOK, r.room.HazVoltagePresent = true, true
	r.stuck[cooler] = false

	// An inhibited analyser is no fault and is left out of readings.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetAnalyserInhibit), Device: 1, Arg: 1}), contract.ResultOK, 0)
	r.p.mu.Lock()
	r.p.bank[0].enter(contract.StateSampling)
	r.p.bank[0].current = 0
	r.p.mu.Unlock()
	rs := r.readings(0, 2*dwell+time.Second)
	if tg = r.tags(); tg.Bank[0].FaultWord != 0 || !tg.Analyser[0].Inhibited {
		t.Errorf("inhibited analyser: faults %b", tg.Bank[0].FaultWord)
	}
	for _, res := range rs {
		if res.AnalyserOK[0] || !res.AnalyserOK[1] || !res.Valid {
			t.Errorf("reading %+v: want slot 2 only", res)
		}
	}
}

func TestInstrumentAlarmOnDelay(t *testing.T) {
	r := newRig(t, 1, 3, true, nil)
	r.p.hw.Analogs[0] = AnalogHW{Kind: contract.AnalogMassFlow, Bank: 1, Role: "mass_flow", Limits: defaultLimits["mass_flow"]}
	r.p.tags.Analog[0] = contract.Analog{Kind: int32(contract.AnalogMassFlow), Bank: 1}
	state := func() contract.AnalogAlarm { return contract.AnalogAlarm(r.tags().Analog[0].AlarmState) }

	r.in.Analog[0].Value = 120
	r.run(dwell) // sampling: pump and inlet on, flow fine
	if state() != contract.AnalogNormal || r.tags().Analog[0].Quality != 0 {
		t.Fatalf("normal flow: %v quality %d", state(), r.tags().Analog[0].Quality)
	}
	r.in.Analog[0].Value = 10 // below the low alarm (30)
	r.run(5 * time.Second)
	if state() != contract.AnalogNormal {
		t.Errorf("alarmed before the on-delay: %v", state())
	}
	r.run(6 * time.Second)
	if state() != contract.AnalogLowAlarm {
		t.Errorf("after the on-delay: %v, want LowAlarm", state())
	}
	r.in.Analog[0].Value = 120
	r.run(ScanPeriod)
	if state() != contract.AnalogNormal {
		t.Errorf("recovered flow: %v", state())
	}
	// With the plant stopped the reading isn't meaningful: never alarmed.
	r.in.Analog[0].Value = 0
	r.room.HazPowerOK, r.room.HazVoltagePresent = false, false
	r.run(20 * time.Second)
	if a := r.tags().Analog[0]; contract.AnalogAlarm(a.AlarmState) != contract.AnalogNormal || a.Quality&contract.AnalogQualityNotActive == 0 {
		t.Errorf("tripped: %+v", a)
	}
}

// The standard program takes its topology from the parameter block, so a
// new arrangement needs no new program (PLAN.md §4.2). A topology change is
// accepted only with every bank in Auto and no route, then everything
// restarts on the new plumbing (PLAN.md §12).
func TestTopologyChange(t *testing.T) {
	r := newRig(t, 1, 6, true, nil)
	r.app() // keep the app heartbeat alive for maintenance mode
	r.run(dwell + time.Second)
	before := r.tags().Bank[0].Result.Seq
	if before == 0 {
		t.Fatal("no readings before the change")
	}
	two := testParams(2, 3)
	two.ConfigVersion = 2

	// Refused while a bank is in maintenance.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeMaintenance)}), contract.ResultOK, 0)
	r.p.WriteParamStage(two)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultRejectedMode, contract.ReasonTopologyBusy)
	if r.tags().Bank[1].Enabled {
		t.Fatal("topology applied while busy")
	}

	// Accepted in Auto: both banks fitted, everything restarting.
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeAuto)}), contract.ResultOK, 0)
	r.run(dwell)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
	tg := r.tags()
	for b := range 2 {
		if !tg.Bank[b].Enabled || contract.BankState(tg.Bank[b].State) != contract.StateRestartPurge {
			t.Errorf("bank %d after the change: enabled %v state %v", b+1, tg.Bank[b].Enabled, contract.BankState(tg.Bank[b].State))
		}
	}
	if tg.Bank[0].Result.Seq < before {
		t.Error("bank 1's reading sequence went backwards")
	}
	if tg.Point[3].Bank != 2 || tg.Device[3].Bank != 2 || tg.Device[contract.BankDeviceNumber(2, contract.BankDevSamplePump)-1].Kind != int32(contract.DeviceSamplePump) {
		t.Errorf("point 4 / its valve / bank 2 pump not re-assigned: %+v %+v", tg.Point[3], tg.Device[3])
	}
	if !tg.Analyser[contract.AnalyserNumber(2, 1)-1].Enabled {
		t.Error("bank 2 analyser not fitted")
	}
	// The restart purge runs: no tube selected, no sample pump, no gas source
	// (the inlet, cooler and condensate pump are its normal running state).
	for i, d := range tg.Device {
		switch contract.DeviceKind(d.Kind) {
		case contract.DevicePurgePump, contract.DeviceSampleInlet, contract.DeviceCooler, contract.DeviceCondensatePump, contract.DeviceNone:
		default:
			if d.Cmd {
				t.Errorf("device %d (%v) on after the change", i+1, contract.DeviceKind(d.Kind))
			}
		}
	}
	// Bank 2 samples its own points after the restart.
	rs := r.readings(1, 60*time.Second+10*time.Second+2*dwell)
	if len(rs) == 0 || rs[0].Point != 4 {
		t.Errorf("bank 2 readings %+v, want from point 4", rs)
	}
	for _, res := range rs {
		if res.Point < 4 || res.Point > 6 || res.Avg[0].COPpm != float32(res.Point) {
			t.Errorf("bank 2 reading %+v not from its own tubes", res)
		}
	}
}

// A PLC with no retained topology (a swapped PLC) can't know what is
// plumbed: it samples nothing and drives nothing until the app pushes.
func TestUnconfigured(t *testing.T) {
	p := New(nil, false)
	r := &rig{t: t, now: t0, p: p, room: simio.Room{HazPowerOK: true, SamplePumpPermit: true, HazVoltagePresent: true}}
	r.run(time.Minute)
	tg := r.tags()
	if !tg.System.Unconfigured || tg.System.RunningDefaults || tg.Bank[0].Enabled || tg.System.ProgramVersion != contract.ProgramVersion {
		t.Fatalf("blank PLC: %+v", tg.System)
	}
	for i, on := range r.out.Device {
		if on {
			t.Errorf("output %d on while unconfigured", i+1)
		}
	}
	prm := testParams(1, 3)
	r.p.WriteParamStage(prm)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdWriteParams)}), contract.ResultOK, 0)
	tg = r.tags()
	if tg.System.Unconfigured || !tg.Bank[0].Enabled || contract.BankState(tg.Bank[0].State) != contract.StateRestartPurge {
		t.Errorf("after the push: %+v bank %+v", tg.System, tg.Bank[0])
	}
}

// Absent hardware is disabled, never faulted: a single-analyser bank with
// no bag port, GC or spans runs clean, and routes to missing kit are refused.
func TestAbsentHardwareNeverFaults(t *testing.T) {
	r := newRig(t, 1, 3, true, func(p *contract.Params) {
		p.Bank[0].AnalyserFitted[1] = false
		p.Bank[0].Options = contract.OptionCalZero
	})
	r.app()
	rs := r.readings(0, 3*dwell)
	tg := r.tags()
	if tg.Bank[0].FaultWord != 0 {
		t.Errorf("fault word %b on a reduced bank", tg.Bank[0].FaultWord)
	}
	if tg.Analyser[1].Enabled {
		t.Error("slot 2 analyser should not be fitted")
	}
	for _, res := range rs {
		if !res.Valid || !res.AnalyserOK[0] {
			t.Errorf("reading %+v", res)
		}
	}
	for i, d := range tg.Device {
		if d.Fault {
			t.Errorf("device %d faulted", i+1)
		}
	}
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdRouteBagIn), Bank: 1}), contract.ResultRejectedTarget, contract.ReasonNotFitted)
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1, Arg: float32(contract.CalGasSpanCO)}), contract.ResultRejectedTarget, contract.ReasonNotFitted)
}
