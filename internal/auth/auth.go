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

// Roles.
const (
	RoleView      = "view"      // see everything, change nothing
	RoleOperate   = "operate"   // acknowledge alarms, maintenance mode, device control, routes
	RoleConfigure = "configure" // push configuration
	RoleEngineer  = "engineer"  // install, approve and activate config packages (Norditech; PLAN.md §18)
	RoleAdmin     = "admin"     // all of the above
)

// AllRoles lists the valid roles.
var AllRoles = []string{RoleView, RoleOperate, RoleConfigure, RoleEngineer, RoleAdmin}

// Has reports whether a user holds a role (admin holds every role, and
// every role includes view). A nil user has no roles.
func Has(u *historian.User, role string) bool {
	if u == nil || u.Disabled {
		return false
	}
	if slices.Contains(u.Roles, RoleAdmin) || slices.Contains(u.Roles, role) {
		return true
	}
	return role == RoleView && len(u.Roles) > 0
}

// ParseRoles parses "operate,configure" into roles, checking each.
func ParseRoles(s string) ([]string, error) {
	var out []string
	for _, r := range strings.Split(s, ",") {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if !slices.Contains(AllRoles, r) {
			return nil, fmt.Errorf("unknown role %q (roles: %s)", r, strings.Join(AllRoles, ", "))
		}
		out = append(out, r)
	}
	return out, nil
}

// MinPassword is the shortest password accepted.
const MinPassword = 8

// HashPassword returns a bcrypt hash.
func HashPassword(pw string) (string, error) {
	if len(pw) < MinPassword {
		return "", fmt.Errorf("password must be at least %d characters", MinPassword)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// ErrBadLogin is returned for a wrong username or password (deliberately
// not saying which).
var ErrBadLogin = errors.New("wrong username or password")

// CheckPassword compares a password with a user's hash.
func CheckPassword(u *historian.User, pw string) error {
	if u == nil || u.Disabled || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(pw)) != nil {
		return ErrBadLogin
	}
	return nil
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

// RandomPassword returns a password for a bootstrap admin.
func RandomPassword() string {
	b := make([]byte, 12)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
