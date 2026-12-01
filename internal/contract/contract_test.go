package contract

import (
	"reflect"
	"strings"
	"testing"
)

// Every contract type must map onto Logix atomic types.
func TestLogixKinds(t *testing.T) {
	types := []any{
		System{}, Bank{}, Reading{}, Gases{}, Analyser{}, Point{}, Device{}, Analog{}, Tags{},
		Cmd{}, CmdAck{}, Params{}, BankParams{}, PointParams{},
	}
	for _, v := range types {
		checkLogix(t, reflect.TypeOf(v), reflect.TypeOf(v).Name())
	}
}

func checkLogix(t *testing.T, typ reflect.Type, path string) {
	t.Helper()
	switch typ.Kind() {
	case reflect.Bool, reflect.Int32, reflect.Int64, reflect.Float32:
	case reflect.Array:
		checkLogix(t, typ.Elem(), path+"[]")
	case reflect.Struct:
		for i := range typ.NumField() {
			f := typ.Field(i)
			if !f.IsExported() {
				t.Errorf("%s.%s: unexported field in contract type", path, f.Name)
			}
			checkLogix(t, f.Type, path+"."+f.Name)
		}
	default:
		t.Errorf("%s: kind %s has no Logix equivalent", path, typ.Kind())
	}
}

// Words must cover every parameter member, in declaration order, one word each.
func TestWordsLayout(t *testing.T) {
	if n := reflect.TypeFor[BankParams]().NumField(); n != BankParamWords {
		t.Fatalf("BankParams has %d fields, BankParamWords = %d", n, BankParamWords)
	}
	if n := reflect.TypeFor[PointParams]().NumField(); n != PointParamWords {
		t.Fatalf("PointParams has %d fields, PointParamWords = %d", n, PointParamWords)
	}

	// For each member of Bank[1] / Point[1], set only that member and check
	// exactly the expected word is non-zero.
	probe := func(name string, elemOf func(p *Params) reflect.Value, base, nfields int) {
		for j := range nfields {
			var p Params
			elem := elemOf(&p)
			f := elem.Field(j)
			switch f.Kind() {
			case reflect.Bool:
				f.SetBool(true)
			case reflect.Int32:
				f.SetInt(7)
			case reflect.Float32:
				f.SetFloat(1.5)
			}
			w := p.Words()
			if len(w) != ParamWords {
				t.Fatalf("len(Words) = %d, want %d", len(w), ParamWords)
			}
			want := base + j
			for k, v := range w {
				if (v != 0) != (k == want) {
					t.Errorf("%s field %s: word %d = %#x (expected only word %d set)",
						name, elem.Type().Field(j).Name, k, v, want)
				}
			}
		}
	}
	probe("Bank[1]", func(p *Params) reflect.Value { return reflect.ValueOf(&p.Bank[1]).Elem() },
		1*BankParamWords, BankParamWords)
	probe("Point[1]", func(p *Params) reflect.Value { return reflect.ValueOf(&p.Point[1]).Elem() },
		MaxBanks*BankParamWords+1*PointParamWords, PointParamWords)
}

func samplePointParams(seq int32) PointParams {
	return PointParams{
		Enabled: true, SeqOrder: seq, Priority: 1,
		PurgeFlowMinLpm: 0.5, PurgeFlowMaxLpm: 5,
		PurgeVacMinKPa: 5, PurgeVacMaxKPa: 80,
		TubeFaultDelayS: 120,
	}
}

func sampleBankParams() BankParams {
	return BankParams{
		FlushS: 60, StabiliseS: 20, ReadWindowS: 10, RestartPurgeS: 3000,
		RestartStabiliseS: 300, ManualTimeoutS: 1800, SampleFlowMinLpm: 1, SampleFlowDelayS: 15,
	}
}

// sample returns a valid 1-bank, 3-point block and its topology.
func sample() (*Params, *Topology) {
	p := &Params{ConfigVersion: 1}
	t := &Topology{}
	t.BankFitted[0] = true
	p.Bank[0] = sampleBankParams()
	for i := range 3 {
		t.PointBank[i] = 1
		p.Point[i] = samplePointParams(int32(i + 1))
	}
	return p, t
}

// The checksum algorithm is part of the contract: the PLC must compute the
// same value. These golden values pin it; if they change, the PLC side must too.
func TestChecksumGolden(t *testing.T) {
	var zero Params
	if got, want := zero.Checksum(), int32(goldenZero); got != want {
		t.Errorf("zero block checksum = %#x, want %#x", uint32(got), uint32(want))
	}
	p, _ := sample()
	if got, want := p.Checksum(), int32(goldenSample); got != want {
		t.Errorf("sample block checksum = %#x, want %#x", uint32(got), uint32(want))
	}
}

// Cross-checked against Python zlib.crc32 over the same word encoding.
const (
	goldenZero   = 0x30a72e57
	goldenSample = 0x598dadca
)

func TestChecksumIgnoresVersionTracksContent(t *testing.T) {
	p, _ := sample()
	c := p.Checksum()
	p.ConfigVersion = 99
	if p.Checksum() != c {
		t.Error("checksum changed with ConfigVersion")
	}
	p.Point[2].Enabled = false
	if p.Checksum() == c {
		t.Error("checksum did not change when a point was disabled")
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(p *Params, t *Topology)
		want   []string // substrings of expected error fields; empty = valid
	}{
		{"valid", func(*Params, *Topology) {}, nil},
		{"version zero", func(p *Params, _ *Topology) { p.ConfigVersion = 0 }, []string{"ConfigVersion"}},
		{"flush too short", func(p *Params, _ *Topology) { p.Bank[0].FlushS = 0 }, []string{"Bank[0].FlushS"}},
		{"unfitted bank ignored", func(p *Params, _ *Topology) { p.Bank[3].FlushS = -5 }, nil},
		{"manual timeout too short", func(p *Params, _ *Topology) { p.Bank[0].ManualTimeoutS = 10 }, []string{"Bank[0].ManualTimeoutS"}},
		{"unfitted point enabled", func(p *Params, _ *Topology) { p.Point[10].Enabled = true }, []string{"Point[10].Enabled"}},
		{"seq duplicate", func(p *Params, _ *Topology) { p.Point[1].SeqOrder = 1 }, []string{"Point[1].SeqOrder"}},
		{"seq out of range", func(p *Params, _ *Topology) { p.Point[1].SeqOrder = 4 }, []string{"Point[1].SeqOrder"}},
		{"priority zero", func(p *Params, _ *Topology) { p.Point[0].Priority = 0 }, []string{"Point[0].Priority"}},
		{"flow min above max", func(p *Params, _ *Topology) { p.Point[0].PurgeFlowMinLpm = 6; p.Point[0].PurgeFlowMaxLpm = 5 }, []string{"Point[0].PurgeFlowMinLpm"}},
		{"vacuum above atmosphere", func(p *Params, _ *Topology) { p.Point[2].PurgeVacMaxKPa = 150 }, []string{"Point[2].PurgeVacMaxKPa"}},
		{"point in unfitted bank", func(_ *Params, t *Topology) { t.PointBank[2] = 2 }, []string{"Point[2].Bank"}},
		{"disabled point still needs seq", func(p *Params, _ *Topology) { p.Point[1].Enabled = false; p.Point[1].SeqOrder = 0 }, []string{"Point[1].SeqOrder"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, topo := sample()
			tc.mutate(p, topo)
			errs := p.Validate(topo)
			if len(errs) != len(tc.want) {
				t.Fatalf("got %d errors %v, want %d %v", len(errs), errs, len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(errs[i].Field, w) {
					t.Errorf("error %d = %v, want field %q", i, errs[i], w)
				}
			}
		})
	}
}

func TestEnumStrings(t *testing.T) {
	cases := map[string]string{
		StateHazTrip.String():         "HazTrip",
		BankState(99).String():        "BankState(99)",
		ModeMaintenance.String():      "Maintenance",
		StepRead.String():             "Read",
		TubeFaultLeak.String():        "Leak",
		DevicePurgePump.String():      "PurgePump",
		CmdWriteParams.String():       "WriteParams",
		ResultRejectedParams.String(): "RejectedParams",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if len(bankStateNames) != int(StatePowerLost)+1 || len(cmdCodeNames) != int(CmdEndRoute)+1 ||
		len(cmdResultNames) != int(ResultRejectedParams)+1 || len(deviceKindNames) != int(DeviceCooler)+1 ||
		len(calGasNames) != int(CalGasAirPumpRm)+1 || len(routeNames) != int(RouteCal)+1 ||
		len(analogKindNames) != int(AnalogTemperature)+1 || len(analogAlarmNames) != int(AnalogHighAlarm)+1 {
		t.Error("enum name table out of step with constants")
	}
}
