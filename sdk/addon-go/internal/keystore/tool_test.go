//go:build darwin || linux

package keystore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeToolDir makes the test binary the operating system's tool: it keeps its entries and a log
// of its argv and environment in the folder the variable names.
const fakeToolDir = "MIKAN_TEST_FAKE_TOOL"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeToolDir); dir != "" && len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(runFakeTool(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runFakeTool(dir string, args []string) int {
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 99
	}
	log, err := os.OpenFile(filepath.Join(dir, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 99
	}
	defer func() { _ = log.Close() }()
	if err := json.NewEncoder(log).Encode(map[string]any{"argv": args, "env": os.Environ()}); err != nil {
		return 99
	}
	return fakeTool(fakeEntries(dir), args, string(stdin))
}

// fakeEntries is a folder with a file for each account.
type fakeEntries string

func (e fakeEntries) path(account string) string {
	return filepath.Join(string(e), "entry-"+base64.RawURLEncoding.EncodeToString([]byte(account)))
}

func (e fakeEntries) get(account string) (string, bool) {
	b, err := os.ReadFile(e.path(account))
	return string(b), err == nil
}

func (e fakeEntries) set(account, secret string) error {
	return os.WriteFile(e.path(account), []byte(secret), 0o600)
}

func (e fakeEntries) remove(account string) bool { return os.Remove(e.path(account)) == nil }

// useFakeTool points tool at the test binary and gives the folder of its log.
func useFakeTool(t *testing.T, tool *string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, before := t.TempDir(), *tool
	*tool = self
	t.Cleanup(func() { *tool = before })
	t.Setenv(fakeToolDir, dir)
	return dir
}

// The store of the operating system takes, gives and drops a key, and the key is in neither the
// arguments nor the environment of its tool.
func testSystemStore(t *testing.T, tool *string) {
	dir := useFakeTool(t, tool)
	key := newKey(t)
	secret := strings.Join(strings.Fields(strings.NewReplacer("-----BEGIN PRIVATE KEY-----", "", "-----END PRIVATE KEY-----", "").Replace(pemOf(t, key))), "")
	t.Setenv(EnvKey, pemOf(t, key))
	s := System()
	account := FormerAccount("acme", "SHA256:a+b/c")
	if _, err := s.Load(account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a key there is none of: %v", err)
	}
	if err := s.Create(account, key); err != nil {
		t.Fatal(err)
	}
	wantKey(t, s, account, key)
	if stored, _ := fakeEntries(dir).get(account); stored != secret {
		t.Error("the tool has got another secret than the base64 of the key")
	}
	for range 2 {
		if err := s.Delete(account); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), secret) || strings.Contains(string(log), "PRIVATE KEY") {
		t.Error("the tool's arguments or environment have the key")
	}
	*tool = filepath.Join(dir, "no such tool")
	if _, err := s.Load("acme"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no tool: %v", err)
	}
}
