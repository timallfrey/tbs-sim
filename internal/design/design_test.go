package design

import (
	"testing"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

func TestDesigns(t *testing.T) {
	all, err := All()
	if err != nil || len(all) == 0 {
		t.Fatalf("designs: %v", err)
	}
	d, err := Get(Ref{"TBS-STD", 1})
	if err != nil {
		t.Fatal(err)
	}
	if d.ProgramVersion != contract.ProgramVersion {
		t.Errorf("TBS-STD rev 1 is for program v%d; the contract is v%d", d.ProgramVersion, contract.ProgramVersion)
	}
	if d.MaxPoints != contract.MaxPoints || d.MaxBanks != contract.MaxBanks {
		t.Errorf("limits %d×%d", d.MaxBanks, d.MaxPoints)
	}
	if _, err := Get(Ref{"TBS-STD", 99}); err == nil {
		t.Error("unknown revision found")
	}
}
