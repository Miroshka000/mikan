package hostchan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The host is woken by the request of its update unit, which says that the addons ask for it.
func TestWakeAddonsAsksTheUpdateUnit(t *testing.T) {
	dir := t.TempDir()
	c := New(dir)
	c.now = func() time.Time { return time.Date(2026, 12, 22, 9, 30, 0, 0, time.FixedZone("", 3*3600)) }
	if err := c.WakeAddons(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "update", "request"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil || len(got) != 2 || got["do"] != "addons" || got["at"] != "2026-12-22T06:30:00Z" {
		t.Fatalf("the request is %s, %v", raw, err)
	}
}

// An update the admin asked for stays what he asked for: the host looks at the addons after it.
func TestWakeAddonsLeavesAnUpdateAsked(t *testing.T) {
	dir := t.TempDir()
	request, asked := filepath.Join(dir, "update", "request"), `{"at":"2026-10-01T00:00:00Z"}`
	if err := os.MkdirAll(filepath.Dir(request), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(request, []byte(asked), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := New(dir).WakeAddons(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(request); err != nil || string(raw) != asked {
		t.Fatalf("the request is %s, %v", raw, err)
	}
}

// A host that cannot be woken is an error, not a silence: whoever asked for an addon tells the admin.
func TestWakeAddonsWithoutAWayToTheHost(t *testing.T) {
	if err := New("").WakeAddons(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("without a data directory: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "update"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := New(dir).WakeAddons(); err == nil {
		t.Error("a file stands where the directory of the requests goes, and the host is woken")
	}
}
