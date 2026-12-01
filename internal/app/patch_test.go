package app

import (
	"encoding/json"
	"testing"
)

func TestPatcher(t *testing.T) {
	p := newPatcher()
	st := State{Site: "S", Points: []PointState{{ID: "P01"}, {ID: "P02"}}, Banks: []BankState{{ID: "A"}}}
	first := p.diff(st)
	if first == nil || first["site"] == nil || len(first["points"].(map[string]json.RawMessage)) != 2 {
		t.Fatalf("first patch should carry everything: %v", first)
	}
	if p.diff(st) != nil {
		t.Error("unchanged state produced a patch")
	}
	st.Points[1].Selected = true
	got := p.diff(st)
	pts, _ := got["points"].(map[string]json.RawMessage)
	if len(got) != 1 || len(pts) != 1 || pts["P02"] == nil {
		t.Errorf("one point changed: patch %v", got)
	}
}
