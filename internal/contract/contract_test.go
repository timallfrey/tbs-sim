package contract

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/contract/def"
)

// zz_generated.go must be exactly what contract.yaml generates: nobody edits
// the generated types by hand.
func TestGeneratedUpToDate(t *testing.T) {
	c, err := def.Load("contract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := c.GoSource()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("zz_generated.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("zz_generated.go is out of date with contract.yaml: run go generate ./internal/contract")
	}
	if ProgramVersion != c.ProgramVersion {
		t.Fatal("ProgramVersion mismatch")
	}
}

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

// Words must cover every parameter member, in declaration order, one word
// per scalar or array element.
func TestWordsLayout(t *testing.T) {
	words := func(typ reflect.Type) int {
		n := 0
		for i := range typ.NumField() {
			if f := typ.Field(i); f.Type.Kind() == reflect.Array {
				n += f.Type.Len()
			} else {
				n++
			}
		}
		return n
	}
	if n := words(reflect.TypeFor[BankParams]()); n != BankParamsWords {
		t.Fatalf("BankParams has %d words, BankParamsWords = %d", n, BankParamsWords)
	}
	if n := words(reflect.TypeFor[PointParams]()); n != PointParamsWords {
		t.Fatalf("PointParams has %d words, PointParamsWords = %d", n, PointParamsWords)
	}

	// For each scalar (or array element) of Bank[1] / Point[1], set only that
	// one and check exactly the expected word is non-zero.
	probe := func(name string, elemOf func(p *Params) reflect.Value, base int) {
		var p0 Params
		typ := elemOf(&p0).Type()
		word := base
		set := func(f reflect.Value) {
			switch f.Kind() {
			case reflect.Bool:
				f.SetBool(true)
			case reflect.Int32:
				f.SetInt(7)
			case reflect.Float32:
				f.SetFloat(1.5)
			}
		}
		for j := range typ.NumField() {
			n := 1
			if typ.Field(j).Type.Kind() == reflect.Array {
				n = typ.Field(j).Type.Len()
			}
			for k := range n {
				var p Params
				f := elemOf(&p).Field(j)
				if f.Kind() == reflect.Array {
					f = f.Index(k)
				}
				set(f)
				w := p.Words()
				if len(w) != ParamsWords {
					t.Fatalf("len(Words) = %d, want %d", len(w), ParamsWords)
				}
				for i, v := range w {
					if (v != 0) != (i == word) {
						t.Errorf("%s field %s[%d]: word %d = %#x (expected only word %d set)",
							name, typ.Field(j).Name, k, i, v, word)
					}
				}
				word++
			}
		}
	}
	probe("Bank[1]", func(p *Params) reflect.Value { return reflect.ValueOf(&p.Bank[1]).Elem() }, 1*BankParamsWords)
	probe("Point[1]", func(p *Params) reflect.Value { return reflect.ValueOf(&p.Point[1]).Elem() },
		MaxBanks*BankParamsWords+1*PointParamsWords)
}

func samplePointParams(seq int32) PointParams {
	return PointParams{
		Enabled: true, SeqOrder: seq, Priority: 1,
		PurgeFlowMinLpm: 0.5, PurgeFlowMaxLpm: 5,
		PurgeVacMinKPa: 5, PurgeVacMaxKPa: 80,
		TubeFaultDelayS: 120,
		Fitted:          true, Bank: 1, PurgeGroup: 1,
	}
}

func sampleBankParams() BankParams {
	return BankParams{
		FlushS: 60, StabiliseS: 20, ReadWindowS: 10, RestartPurgeS: 3000,
		RestartStabiliseS: 300, ManualTimeoutS: 1800, SampleFlowMinLpm: 1, SampleFlowDelayS: 15,
		Fitted: true, AnalyserFitted: [MaxAnalysersPerBank]bool{true, false}, PurgePumps: 1,
	}
}

// sample returns a valid 1-bank, 3-point block.
func sample() *Params {
	p := &Params{ConfigVersion: 1}
	p.Bank[0] = sampleBankParams()
	for i := range 3 {
		p.Point[i] = samplePointParams(int32(i + 1))
	}
	return p
}

// The checksum algorithm is part of the contract: the PLC must compute the
// same value. These golden values pin it; if they change, the PLC side must too.
func TestChecksumGolden(t *testing.T) {
	var zero Params
	if got := uint32(zero.Checksum()); got != goldenZero {
		t.Errorf("zero block checksum = %#x, want %#x", got, goldenZero)
	}
	if got := uint32(sample().Checksum()); got != goldenSample {
		t.Errorf("sample block checksum = %#x, want %#x", got, goldenSample)
	}
}

// Cross-checked against Python zlib.crc32 over the same word encoding
// (program version 3: topology, site and last-resort members included).
const (
	goldenZero   uint32 = 0xb7e82561
	goldenSample uint32 = 0x2786ca9
)

func TestChecksumIgnoresVersionTracksContent(t *testing.T) {
	p := sample()
	c := p.Checksum()
	p.ConfigVersion = 99
	if p.Checksum() != c {
		t.Error("checksum changed with ConfigVersion")
	}
	p.Point[2].Enabled = false
	if p.Checksum() == c {
		t.Error("checksum did not change when a point was disabled")
	}
	q := sample()
	q.Point[2].PurgeGroup = 2
	if q.Checksum() == c {
		t.Error("checksum did not change with the topology")
	}
}

// twoBanks returns a valid block: bank 1 points 1–3, bank 2 points 4–5.
func twoBanks() *Params {
	p := sample()
	p.Bank[1] = sampleBankParams()
	p.Bank[1].PurgePumps = 2
	p.Point[3], p.Point[4] = samplePointParams(1), samplePointParams(2)
	p.Point[3].Bank, p.Point[4].Bank = 2, 2
	p.Point[4].PurgeGroup = 2
	return p
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(p *Params)
		want   []string // substrings of expected error fields; empty = valid
	}{
		{"valid", func(*Params) {}, nil},
		{"version zero", func(p *Params) { p.ConfigVersion = 0 }, []string{"ConfigVersion"}},
		{"flush too short", func(p *Params) { p.Bank[0].FlushS = 0 }, []string{"Bank[0].FlushS"}},
		{"unfitted bank ignored", func(p *Params) { p.Bank[3].FlushS = -5 }, nil},
		{"manual timeout too short", func(p *Params) { p.Bank[0].ManualTimeoutS = 10 }, []string{"Bank[0].ManualTimeoutS"}},
		{"unfitted point enabled", func(p *Params) { p.Point[10].Enabled = true }, []string{"Point[10].Enabled"}},
		{"unfitted point with a bank", func(p *Params) { p.Point[10].Bank = 1 }, []string{"Point[10].Bank"}},
		{"seq duplicate", func(p *Params) { p.Point[1].SeqOrder = 1 }, []string{"Point[1].SeqOrder"}},
		{"seq out of range", func(p *Params) { p.Point[1].SeqOrder = 4 }, []string{"Point[1].SeqOrder"}},
		{"priority zero", func(p *Params) { p.Point[0].Priority = 0 }, []string{"Point[0].Priority"}},
		{"flow min above max", func(p *Params) { p.Point[0].PurgeFlowMinLpm = 6; p.Point[0].PurgeFlowMaxLpm = 5 }, []string{"Point[0].PurgeFlowMinLpm"}},
		{"vacuum above atmosphere", func(p *Params) { p.Point[2].PurgeVacMaxKPa = 150 }, []string{"Point[2].PurgeVacMaxKPa"}},
		{"point in unfitted bank", func(p *Params) { p.Point[2].Bank = 2 }, []string{"Point[2].Bank"}},
		{"disabled point still needs seq", func(p *Params) { p.Point[1].Enabled = false; p.Point[1].SeqOrder = 0 }, []string{"Point[1].SeqOrder"}},
		{"no slot-1 analyser", func(p *Params) { p.Bank[0].AnalyserFitted = [2]bool{false, true} }, []string{"Bank[0].AnalyserFitted"}},
		{"no purge pumps", func(p *Params) { p.Bank[0].PurgePumps = 0 }, []string{"Bank[0].PurgePumps", "Point[0].PurgeGroup", "Point[1].PurgeGroup", "Point[2].PurgeGroup"}},
		{"purge group missing", func(p *Params) { p.Point[1].PurgeGroup = 2 }, []string{"Point[1].PurgeGroup"}},
		{"unknown option", func(p *Params) { p.Bank[0].Options = 1 << 20 }, []string{"Bank[0].Options"}},
		{"crossover without option", func(p *Params) { p.Bank[0].CrossoverBank = 2 }, []string{"Bank[0].CrossoverBank"}},
		{"crossover to itself", func(p *Params) { p.Bank[0].Options = OptionCrossover; p.Bank[0].CrossoverBank = 1 }, []string{"Bank[0].CrossoverBank"}},
		{"fitted bank without points", func(p *Params) { p.Bank[2] = sampleBankParams() }, []string{"Bank[2].Fitted"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := sample()
			tc.mutate(p)
			checkErrs(t, p.Validate(), tc.want)
		})
	}
}

func TestValidateTwoBanks(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(p *Params)
		want   []string
	}{
		{"valid", func(*Params) {}, nil},
		{"crossover", func(p *Params) { p.Bank[0].Options = OptionCrossover; p.Bank[0].CrossoverBank = 2 }, nil},
		{"spare port between banks", func(p *Params) {
			p.Point[5], p.Point[6] = p.Point[4], p.Point[3]
			p.Point[3], p.Point[4] = PointParams{}, PointParams{}
		}, nil},
		{"banks interleaved", func(p *Params) { p.Point[2], p.Point[3] = p.Point[3], p.Point[2] }, []string{"Point[3].Bank"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := twoBanks()
			tc.mutate(p)
			checkErrs(t, p.Validate(), tc.want)
		})
	}
}

func checkErrs(t *testing.T, errs []ParamError, want []string) {
	t.Helper()
	if len(errs) != len(want) {
		t.Fatalf("got %d errors %v, want %d %v", len(errs), errs, len(want), want)
	}
	for i, w := range want {
		if !strings.Contains(errs[i].Field, w) {
			t.Errorf("error %d = %v, want field %q", i, errs[i], w)
		}
	}
}

func TestTopology(t *testing.T) {
	p := twoBanks()
	topo := p.Topology()
	if got := topo.BankPoints(2); !reflect.DeepEqual(got, []int32{4, 5}) {
		t.Errorf("bank 2 points %v", got)
	}
	if !topo.BankFitted[1] || topo.BankFitted[2] {
		t.Error("fitted banks wrong")
	}
	q := twoBanks()
	q.Bank[0].FlushS = 99
	q.Point[0].Enabled = false
	if !p.SameTopology(q) {
		t.Error("timing and enable changes are not topology changes")
	}
	q.Point[4].PurgeGroup = 1
	if p.SameTopology(q) {
		t.Error("purge group change is a topology change")
	}
	if !p.ValidTopology() {
		t.Error("valid topology rejected")
	}
	q = twoBanks()
	q.Bank[0].FlushS = 0 // bad timing, good topology
	if !q.ValidTopology() || len(q.Validate()) == 0 {
		t.Error("ValidTopology should ignore timings")
	}
	q.Point[2].Bank = 3
	if q.ValidTopology() {
		t.Error("point in unfitted bank accepted as a topology")
	}
	var zero Params
	if zero.ValidTopology() {
		t.Error("empty block is not a usable topology")
	}
}

func TestNumbering(t *testing.T) {
	if BankDeviceNumber(1, BankDevSamplePump) != 41 || BankDeviceNumber(4, BankDevCooler) != 119 {
		t.Error("bank device blocks moved")
	}
	if BankAnalogNumber(2, BankAnSampleVacuum) != 7 || AnalogAnalyserRoomTemp != 25 {
		t.Error("analog blocks moved")
	}
	if AnalyserNumber(1, 1) != 1 || AnalyserNumber(3, 2) != 6 {
		t.Error("analyser numbering moved")
	}
	seen := map[BankDevice]bool{}
	for _, d := range StandardBankDevices {
		if seen[d.Pos] || d.Pos < 0 || int(d.Pos) >= BankDeviceBlock {
			t.Errorf("bad position %d", d.Pos)
		}
		seen[d.Pos] = true
	}
	p := sample()
	p.Bank[0].Options = OptionBagIn | OptionCalZero
	fitted := map[DeviceKind]int{}
	for _, d := range StandardBankDevices {
		if p.DeviceFitted(1, d) {
			fitted[d.Kind]++
		}
	}
	want := map[DeviceKind]int{DeviceSamplePump: 1, DevicePurgePump: 1, DeviceSampleInlet: 1, DeviceCalZero: 1,
		DeviceBagIn: 1, DeviceAnalyserBypass: 1, DeviceCondensatePump: 1, DeviceCooler: 1}
	if !reflect.DeepEqual(fitted, want) {
		t.Errorf("fitted devices %v, want %v", fitted, want)
	}
	if p.DeviceFitted(2, StandardBankDevices[0]) {
		t.Error("device in an unfitted bank")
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
		DeviceBagOut.String():         "BagOut",
		CalGas(0).String():            "None",
		CmdWriteParams.String():       "WriteParams",
		ResultRejectedParams.String(): "RejectedParams",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if c, ok := ParseCmdCode("EndRoute"); !ok || c != CmdEndRoute {
		t.Error("ParseCmdCode")
	}
	if _, ok := ParseCmdCode("Nope"); ok {
		t.Error("ParseCmdCode accepted an unknown name")
	}
}
