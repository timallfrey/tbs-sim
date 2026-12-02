package auth

import (
	"slices"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/historian"
)

func TestRoles(t *testing.T) {
	op := &historian.User{Roles: []string{RoleOperator}}
	tech := &historian.User{Roles: []string{RoleTechnician}}
	sa := &historian.User{Roles: []string{RoleSiteAdmin}}
	eng := &historian.User{Roles: []string{RoleEngineer}}
	legacyOp := &historian.User{Roles: []string{"operate"}} // M5 accounts before migration
	none := &historian.User{}
	off := &historian.User{Roles: []string{RoleEngineer}, Disabled: true}
	cases := []struct {
		u    *historian.User
		role string
		want bool
	}{
		{op, RoleOperator, true}, {op, RoleTechnician, false},
		{tech, RoleOperator, true}, {tech, RoleTechnician, true}, {tech, RoleSiteAdmin, false},
		{sa, RoleTechnician, true}, {sa, RoleEngineer, false},
		{eng, RoleOperator, true}, {eng, RoleSiteAdmin, true}, {eng, RoleEngineer, true},
		{legacyOp, RoleTechnician, true}, {legacyOp, RoleSiteAdmin, false},
		{none, RoleOperator, false}, {off, RoleOperator, false}, {nil, RoleOperator, false},
		{eng, "", false}, // viewing is not a role check
	}
	for _, c := range cases {
		if got := Has(c.u, c.role); got != c.want {
			t.Errorf("Has(%v, %q) = %v", c.u.Roles, c.role, got)
		}
	}
	if Top(sa) != RoleSiteAdmin || Top(none) != "" {
		t.Error("Top")
	}
	if _, err := ParseRoles("operator, wizard"); err == nil {
		t.Error("unknown role accepted")
	}
	if rs, err := ParseRoles("view, operate,configure, admin, technician"); err != nil || !slices.Equal(rs, []string{RoleTechnician, RoleSiteAdmin, RoleEngineer}) {
		t.Errorf("legacy roles map: %v %v", rs, err)
	}
}

func TestPINsAndTokens(t *testing.T) {
	for _, bad := range []string{"12345", "1234567890123", "12a456", "111111", "123456", "987654", ""} {
		if ValidPIN(bad) == nil {
			t.Errorf("PIN %q accepted", bad)
		}
	}
	for _, good := range []string{"640281", "13572468", "000123"} {
		if err := ValidPIN(good); err != nil {
			t.Errorf("PIN %q refused: %v", good, err)
		}
	}
	h, err := HashPIN("640281")
	if err != nil {
		t.Fatal(err)
	}
	u := &historian.User{PasswordHash: h}
	if CheckPIN(u, "640281") != nil || CheckPIN(u, "640282") == nil || CheckPIN(nil, "640281") == nil {
		t.Error("PIN check")
	}
	for range 20 {
		if p := RandomPIN(); len(p) != 8 || ValidPIN(p) != nil {
			t.Errorf("random PIN %q", p)
		}
	}
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b || len(a) < 40 || HashToken(a) == a || HashToken(a) != HashToken(a) {
		t.Error("tokens")
	}
}
