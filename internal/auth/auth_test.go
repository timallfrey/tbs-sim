package auth

import (
	"testing"

	"github.com/timallfrey/tbs-sim/internal/historian"
)

func TestRoles(t *testing.T) {
	op := &historian.User{Roles: []string{RoleOperate}}
	admin := &historian.User{Roles: []string{RoleAdmin}}
	viewer := &historian.User{Roles: []string{RoleView}}
	none := &historian.User{}
	off := &historian.User{Roles: []string{RoleAdmin}, Disabled: true}
	cases := []struct {
		u    *historian.User
		role string
		want bool
	}{
		{op, RoleOperate, true}, {op, RoleView, true}, {op, RoleConfigure, false},
		{admin, RoleConfigure, true}, {viewer, RoleOperate, false}, {viewer, RoleView, true},
		{none, RoleView, false}, {off, RoleView, false}, {nil, RoleView, false},
	}
	for _, c := range cases {
		if got := Has(c.u, c.role); got != c.want {
			t.Errorf("Has(%+v, %s) = %v", c.u, c.role, got)
		}
	}
	if _, err := ParseRoles("operate, wizard"); err == nil {
		t.Error("unknown role accepted")
	}
	if rs, err := ParseRoles("operate,configure"); err != nil || len(rs) != 2 {
		t.Errorf("%v %v", rs, err)
	}
}

func TestPasswordsAndTokens(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Error("short password accepted")
	}
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	u := &historian.User{PasswordHash: h}
	if CheckPassword(u, "correct horse") != nil || CheckPassword(u, "wrong horse!") == nil {
		t.Error("password check")
	}
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b || len(a) < 40 || HashToken(a) == a || HashToken(a) != HashToken(a) {
		t.Error("tokens")
	}
}
