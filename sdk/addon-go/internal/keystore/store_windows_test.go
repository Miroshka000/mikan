package keystore

import (
	"crypto/rand"
	"errors"
	"testing"
)

// The test takes a credential of its own in the user's Credential Manager and drops it.
func TestCredentialManager(t *testing.T) {
	s, key := System(), newKey(t)
	account := FormerAccount("test-"+rand.Text(), "SHA256:a+b/c")
	t.Cleanup(func() {
		if err := s.Delete(account); err != nil {
			t.Error(err)
		}
	})
	if _, err := s.Load(account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a key there is none of: %v", err)
	}
	if err := s.Create(account, key); err != nil {
		t.Fatal(err)
	}
	wantKey(t, s, account, key)
	if err := s.Delete(account); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(account); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted key: %v", err)
	}
}
