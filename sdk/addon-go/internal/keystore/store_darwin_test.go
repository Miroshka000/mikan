package keystore

import (
	"fmt"
	"os"
	"regexp"
	"testing"
)

func TestKeychain(t *testing.T) { testSystemStore(t, &securityTool) }

var addLine = regexp.MustCompile(`^add-generic-password -U -s "mikan-addon" -a "([^"]+)" -w "([A-Za-z0-9+/=]+)"\n$`)

// fakeTool is security: -i takes its commands from stdin, find-generic-password -w ends in a
// newline, and an item there is none of is exit code 44.
func fakeTool(entries fakeEntries, args []string, stdin string) int {
	switch args[0] {
	case "-i":
		add := addLine.FindStringSubmatch(stdin)
		if add == nil || entries.set(add[1], add[2]) != nil {
			fmt.Fprintln(os.Stderr, "security: bad line")
		}
	case "find-generic-password":
		secret, ok := entries.get(args[4])
		if !ok {
			return exitItemNotFound
		}
		fmt.Println(secret)
	case "delete-generic-password":
		if !entries.remove(args[4]) {
			return exitItemNotFound
		}
	}
	return 0
}
