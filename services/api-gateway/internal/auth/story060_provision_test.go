package auth

import (
	"context"
	"errors"
	"testing"
)

type story060ProvisionRecorder struct{ usernames []string }

func (s *story060ProvisionRecorder) ProvisionStory060SchoolAdmin(_ context.Context, username, _, _ string) error {
	s.usernames = append(s.usernames, username)
	return nil
}

func TestProvisionStory060SchoolAdminUsesDedicatedAccount(t *testing.T) {
	store := &story060ProvisionRecorder{}
	if err := ProvisionStory060SchoolAdmin(t.Context(), store, "School-Admin!2026"); err != nil {
		t.Fatal(err)
	}
	if len(store.usernames) != 1 || store.usernames[0] != "story060_school_admin" {
		t.Fatalf("unexpected provisioned users: %v", store.usernames)
	}
}

func TestProvisionStory060SchoolAdminRejectsWeakPasswords(t *testing.T) {
	err := ProvisionStory060SchoolAdmin(t.Context(), &story060ProvisionRecorder{}, "weak")
	if !errors.Is(err, ErrStory060ProvisioningInput) {
		t.Fatalf("expected provisioning input rejection, got %v", err)
	}
}
