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
	hw  *Hardware
	in  simio.Inputs
	out simio.Outputs
	now time.Time

	room       simio.Room
	flow, vac  [contract.MaxPoints]float32 // 0 = nominal
	analyserNG [contract.MaxAnalysers]bool // comms lost
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testParams: short timings so tests run quickly in sim time.
func testParams(hw *Hardware) contract.Params {
	p := defaultParams(hw)
	p.ConfigVersion = 1
	for i, fitted := range hw.Topology.BankFitted {
		if fitted {
			p.Bank[i] = contract.BankParams{
				FlushS: 10, StabiliseS: 5, ReadWindowS: 5, RestartPurgeS: 60, RestartStabiliseS: 10,
				ManualTimeoutS: 120, SampleFlowMinLpm: 1, SampleFlowDelayS: 5,
			}
		}
	}
	for n := range p.Point {
		if hw.Topology.PointBank[n] != 0 {
			pp := &p.Point[n]
			pp.PurgeFlowMinLpm, pp.PurgeFlowMaxLpm = 0.5, 5
			pp.PurgeVacMinKPa, pp.PurgeVacMaxKPa = 5, 80
			pp.TubeFaultDelayS = 10
		}
	}
	return p
}

// testHardware: banks × points, two analysers per bank.
func testHardware(banks, points int) *Hardware {
	hw := &Hardware{}
	a := 0
	for b := range banks {
		hw.Topology.BankFitted[b] = true
		for i := range points {
			hw.Topology.PointBank[b*points+i] = int32(b + 1)
		}
		for s := range 2 {
			hw.Analysers[a] = AnalyserHW{Fitted: true, Bank: int32(b + 1), Slot: int32(s + 1)}
			a++
		}
	}
	return hw
}

func newRig(t *testing.T, banks, points int, warm bool, mutate func(*contract.Params)) *rig {
	t.Helper()
	hw := testHardware(banks, points)
	prm := testParams(hw)
	if mutate != nil {
		mutate(&prm)
	}
	r := &rig{t: t, hw: hw, now: t0, p: New(hw, &prm, warm)}
	r.room = simio.Room{HazPowerOK: true, SamplePumpPermit: true, FanOK: true, HazVoltagePresent: true}
	return r
}

func (r *rig) plant() {
	in, out := &r.in, &r.out
	in.Room = r.room
	haz := r.room.HazPowerOK && r.room.HazVoltagePresent
	var selected [contract.MaxBanks]int32
	for b := range contract.MaxBanks {
		in.PurgePumpFb[b] = haz && out.PurgePump[b]
		in.SamplePumpFb[b] = haz && r.room.SamplePumpPermit && out.SamplePump[b]
	}
	for n, bank := range r.hw.Topology.PointBank {
		if bank == 0 {
			continue
		}
		running := in.PurgePumpFb[bank-1]
		if out.PointValve[n] {
			running = in.SamplePumpFb[bank-1]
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
		if in.SamplePumpFb[b] && selected[b] != 0 {
			in.SampleFlowLpm[b] = 2
		}
	}
	for i, a := range r.hw.Analysers {
		if !a.Fitted {
			continue
		}
		in.Analyser[i] = simio.AnalyserIn{CommsOK: haz && !r.analyserNG[i]}
		if in.Analyser[i].CommsOK {
			in.Analyser[i].Values = contract.Gases{COPpm: float32(selected[a.Bank-1]), O2Pct: 20.9}
		}
	}
}

func (r *rig) run(d time.Duration) {
	for end := r.now.Add(d); r.now.Before(end); r.now = r.now.Add(ScanPeriod) {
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
	if r.out.PurgePump[0] || r.out.SamplePump[0] {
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
		pp := testParams(r.hw).Point[0]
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
	hw := testHardware(1, 3)
	prm := testParams(hw)
	p := New(hw, &prm, true)
	// A command left in the tag from before a restart must not run.
	p.WriteCmd(contract.Cmd{Seq: 41, Code: int32(contract.CmdSetMode), Bank: 1, Arg: float32(contract.ModeStopped)})
	r := &rig{t: t, hw: hw, now: t0, p: p, room: simio.Room{HazPowerOK: true, SamplePumpPermit: true, HazVoltagePresent: true}}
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
	r.wantAck(r.cmd(contract.Cmd{Code: int32(contract.CmdStartCalRoute), Bank: 1}), contract.ResultRejectedCode, contract.ReasonNotImplemented)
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
	if !r.out.BagValve[0] || !r.tags().Device[bag-1].ManualOverride {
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
	if r.out.BagValve[0] {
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
	hw := testHardware(2, 3)
	bad := testParams(hw)
	bad.Point[0].SeqOrder = 9
	p := New(hw, &bad, false)
	tg := p.Snapshot()
	if !tg.System.RunningDefaults || tg.ParamActive.ConfigVersion != 0 {
		t.Error("invalid retained params should give RunningDefaults")
	}
	if !tg.ParamActive.Point[5].Enabled || tg.ParamActive.Point[5].SeqOrder != 3 {
		t.Errorf("default point 6 = %+v, want enabled, SeqOrder 3", tg.ParamActive.Point[5])
	}
	r := &rig{t: t, hw: hw, now: t0, p: p, room: simio.Room{HazPowerOK: true, SamplePumpPermit: true, HazVoltagePresent: true}}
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
	if r.out.PurgePump[0] || r.out.SamplePump[0] {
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
