// Package auth holds users' credentials and roles: bcrypt password hashes,
// random session tokens (stored only as hashes), and role checks.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/timallfrey/tbs-sim/internal/historian"
)

// Roles (PLAN.md §18). Viewing needs no role and no login. Each role
// includes the ones below it: Operator ⊂ Technician ⊂ Site Admin ⊂ Engineer.
const (
	RoleOperator   = "operator"   // acknowledge and shelve alarms, sample a point now, bag samples, notes
	RoleTechnician = "technician" // manual mode, devices, calibration, tube fault reset, operational settings within limits
	RoleSiteAdmin  = "site_admin" // site users and stations, second approvals, alarm levels within limits
	RoleEngineer   = "engineer"   // config packages; Norditech staff only, one account per person per site
)

// AllRoles lists the roles, lowest first.
var AllRoles = []string{RoleOperator, RoleTechnician, RoleSiteAdmin, RoleEngineer}

// legacy maps the M5 role names onto the new ones.
var legacy = map[string]string{"operate": RoleTechnician, "configure": RoleSiteAdmin, "admin": RoleEngineer}

// Rank is a role's place in the hierarchy (0 = viewer, no role).
func Rank(role string) int {
	if r, ok := legacy[role]; ok {
		role = r
	}
	return slices.Index(AllRoles, role) + 1
}

// Level is the highest role a user holds (0 = viewer).
func Level(u *historian.User) int {
	if u == nil || u.Disabled {
		return 0
	}
	n := 0
	for _, r := range u.Roles {
		n = max(n, Rank(r))
	}
	return n
}

// Has reports whether a user holds a role or one above it. A nil or
// disabled user holds none.
func Has(u *historian.User, role string) bool {
	need := Rank(role)
	return need > 0 && Level(u) >= need
}

// Top returns the highest role a user holds, or "" for a viewer.
func Top(u *historian.User) string {
	if l := Level(u); l > 0 {
		return AllRoles[l-1]
	}
	return ""
}

// ParseRoles parses "technician,site_admin" into roles, checking each (the
// M5 names operate, configure and admin are accepted and mapped).
func ParseRoles(s string) ([]string, error) {
	var out []string
	for _, r := range strings.Split(s, ",") {
		r = strings.TrimSpace(r)
		if r == "" || r == "view" || r == "viewer" {
			continue
		}
		if m, ok := legacy[r]; ok {
			r = m
		}
		if !slices.Contains(AllRoles, r) {
			return nil, fmt.Errorf("unknown role %q (roles: %s)", r, strings.Join(AllRoles, ", "))
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out, nil
}

// PIN rules (PLAN.md §18): sign-on is username + PIN.
// VERIFY: length rules with the sites (PLAN.md §12).
const (
	MinPIN = 6
	MaxPIN = 12
)

// ErrBadPIN says what a valid PIN is.
var ErrBadPIN = fmt.Errorf("a PIN is %d to %d digits", MinPIN, MaxPIN)

// ValidPIN checks a new PIN: digits only, 6–12 of them, not all the same
// digit and not a straight run (123456, 987654).
func ValidPIN(pin string) error {
	if len(pin) < MinPIN || len(pin) > MaxPIN || strings.Trim(pin, "0123456789") != "" {
		return ErrBadPIN
	}
	same, up, down := true, true, true
	for i := 1; i < len(pin); i++ {
		d := int(pin[i]) - int(pin[i-1])
		same, up, down = same && d == 0, up && d == 1, down && d == -1
	}
	if same || up || down {
		return errors.New("that PIN is too easy to guess: avoid repeated digits and straight runs")
	}
	return nil
}

// HashPIN returns a bcrypt hash of a valid PIN.
func HashPIN(pin string) (string, error) {
	if err := ValidPIN(pin); err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
	return string(h), err
}

// ErrBadLogin is returned for a wrong username or PIN (deliberately not
// saying which).
var ErrBadLogin = errors.New("wrong username or PIN")

// CheckPIN compares a PIN with a user's hash. (M5 accounts' passwords
// still verify until they set a PIN.)
func CheckPIN(u *historian.User, pin string) error {
	if u == nil || u.Disabled || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(pin)) != nil {
		return ErrBadLogin
	}
	return nil
}

// RandomPIN returns an 8-digit PIN for a bootstrap or reset account.
func RandomPIN() string {
	for {
		b := make([]byte, 8)
		rand.Read(b)
		for i := range b {
			b[i] = '0' + b[i]%10
		}
		if ValidPIN(string(b)) == nil {
			return string(b)
		}
	}
}

// NewToken returns a random session token for the cookie.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken is what the store keeps for a token.
func HashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}
