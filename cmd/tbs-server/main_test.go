package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/timallfrey/tbs-sim/internal/auth"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// With TBS_ADMIN_PIN set (make server does), admin can always sign on with
// it: an existing admin from an older bench (another PIN, a pending
// change, disabled, an M5 role) is put right.
func TestBootstrapAdminOnTheBench(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := historian.NewMemory()
	h, _ := auth.HashPIN("482915")
	store.CreateUser(ctx, &historian.User{Username: "admin", DisplayName: "Old", PasswordHash: h, Roles: []string{"admin"}, MustChangePIN: true, Disabled: true})
	store.CreateUser(ctx, &historian.User{Username: "tim", DisplayName: "Tim", PasswordHash: h, Roles: []string{auth.RoleOperator}})
	t.Setenv("TBS_ADMIN_PIN", "640281")
	if err := bootstrapAdmin(ctx, store, log); err != nil {
		t.Fatal(err)
	}
	u, err := store.UserByName(ctx, "admin")
	if err != nil || auth.CheckPIN(u, "640281") != nil || u.MustChangePIN || u.Disabled || !auth.Has(u, auth.RoleEngineer) {
		t.Fatalf("admin after bootstrap: %+v, %v", u, err)
	}
	if tim, _ := store.UserByName(ctx, "tim"); auth.CheckPIN(tim, "482915") != nil {
		t.Error("other users' PINs changed")
	}

	// A fresh store with no users: admin is created with it.
	fresh := historian.NewMemory()
	if err := bootstrapAdmin(ctx, fresh, log); err != nil {
		t.Fatal(err)
	}
	if u, err := fresh.UserByName(ctx, "admin"); err != nil || auth.CheckPIN(u, "640281") != nil {
		t.Errorf("fresh admin %+v, %v", u, err)
	}
}
