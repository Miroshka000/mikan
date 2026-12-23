package keystore

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func TestSecretTool(t *testing.T) { testSystemStore(t, &secretTool) }

func TestSecretToolWithoutService(t *testing.T) {
	useFakeTool(t, &secretTool)
	s := System()
	if _, err := s.Load("no-service"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Load: %v", err)
	}
	if err := s.Delete("no-service"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Delete: %v", err)
	}
	if err := (systemBackend{}).Set("no-service", "secret"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Set: %v", err)
	}
}

// fakeTool is secret-tool: lookup and clear exit with 1 for an entry there is none of.
func fakeTool(entries fakeEntries, args []string, stdin string) int {
	account := args[len(args)-1]
	if account == "no-service" {
		fmt.Fprintln(os.Stderr, "secret-tool: Cannot autolaunch D-Bus without X11 $DISPLAY")
		return 1
	}
	switch args[0] {
	case "lookup":
		secret, ok := entries.get(account)
		if !ok {
			return 1
		}
		fmt.Print(secret)
	case "clear":
		if !entries.remove(account) {
			return 1
		}
	case "store":
		if entries.set(account, stdin) != nil {
			return 1
		}
	}
	return 0
}
