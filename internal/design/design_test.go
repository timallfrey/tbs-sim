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
	d, err := Latest("TBS-STD")
	if err != nil {
		t.Fatal(err)
	}
	if d.ProgramVersion != contract.ProgramVersion {
		t.Errorf("TBS-STD rev %d is for program v%d; the contract is v%d", d.Revision, d.ProgramVersion, contract.ProgramVersion)
	}
	if d.LastResort == nil || len(d.LastResort.Classes) == 0 {
		t.Error("the latest revision has no last-resort classes")
	}
	// Published revisions stay as they were: rev 1 is for program v2.
	if r1, err := Get(Ref{"TBS-STD", 1}); err != nil || r1.ProgramVersion != 2 || r1.LastResort != nil {
		t.Errorf("rev 1 changed: %+v, %v", r1, err)
	}
	if d.MaxPoints != contract.MaxPoints || d.MaxBanks != contract.MaxBanks {
		t.Errorf("limits %d×%d", d.MaxBanks, d.MaxPoints)
	}
	if _, err := Get(Ref{"TBS-STD", 99}); err == nil {
		t.Error("unknown revision found")
	}
}
