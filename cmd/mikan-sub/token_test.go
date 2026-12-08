package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The key comes from the file MIKAN_SUB_TOKEN_FILE names, trimmed, or from MIKAN_SUB_TOKEN on
// servers set up before the file; the file wins over a variable left from before, and a file
// that is not a small regular file stops the relay.
func TestRelayToken(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key := write("key", "mk_from_file\n")
	big := write("big", strings.Repeat("k", maxTokenFile+1))
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	for name, c := range map[string]struct {
		vars map[string]string
		want string
		bad  bool
	}{
		"the variable of an older installer": {vars: map[string]string{"MIKAN_SUB_TOKEN": "mk_from_env"}, want: "mk_from_env"},
		"the file":                           {vars: map[string]string{"MIKAN_SUB_TOKEN_FILE": key}, want: "mk_from_file"},
		"the file over a variable left":      {vars: map[string]string{"MIKAN_SUB_TOKEN_FILE": key, "MIKAN_SUB_TOKEN": "mk_old"}, want: "mk_from_file"},
		"neither":                            {vars: map[string]string{}, want: ""},
		"a file that is not there":           {vars: map[string]string{"MIKAN_SUB_TOKEN_FILE": filepath.Join(dir, "none")}, bad: true},
		"a directory":                        {vars: map[string]string{"MIKAN_SUB_TOKEN_FILE": dir}, bad: true},
		"a file too big":                     {vars: map[string]string{"MIKAN_SUB_TOKEN_FILE": big}, bad: true},
	} {
		got, err := relayToken(env(c.vars))
		if c.bad != (err != nil) || got != c.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if err != nil && strings.Contains(err.Error(), "mk_") {
			t.Errorf("%s: the error shows the key: %v", name, err)
		}
	}
}
