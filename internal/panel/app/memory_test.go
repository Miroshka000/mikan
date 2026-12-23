package app

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

// The runtime's soft limit is 0.7 of the container's, and there is none where the container has none
// or the admin set his own.
func TestLimitMemory(t *testing.T) {
	const gib = "1073741824\n"
	before := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(before) })
	for _, c := range []struct {
		name, file, text, own string
		want                  int64
	}{
		{"cgroup v2", "memory.max", gib, "", 751619276},
		{"cgroup v1", "memory/memory.limit_in_bytes", gib, "", 751619276},
		{"no limit, v2", "memory.max", "max\n", "", 0},
		{"no limit, v1", "memory/memory.limit_in_bytes", "9223372036854771712\n", "", 0},
		{"no container", "other", gib, "", 0},
		{"the admin's own", "memory.max", gib, "123MiB", 0},
	} {
		t.Setenv("GOMEMLIMIT", c.own)
		debug.SetMemoryLimit(before)
		root := t.TempDir()
		file := filepath.Join(root, c.file)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		inForce := c.want
		if inForce == 0 {
			inForce = before
		}
		if got := limitMemory(root); got != c.want || debug.SetMemoryLimit(-1) != inForce {
			t.Errorf("%s: %d, want %d; in force %d", c.name, got, c.want, debug.SetMemoryLimit(-1))
		}
	}
}
