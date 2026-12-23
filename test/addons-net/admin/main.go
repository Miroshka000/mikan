// Command admin does on the stand's panel what its admin does in the browser, for whoever sets the
// stand up from a shell (stand.sh):
//
//	admin install MANIFEST [SIG]   approves an addon of his own with all it asks for, and prints its id
//
// Where the panel is comes in the environment (package panelapi).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/panelapi"
)

func main() { command.Main("admin", run) }

func run(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) < 2 || len(args) > 3 || args[0] != "install" {
		return command.Usage(errors.New("admin install MANIFEST [SIG]"))
	}
	site, there := panelapi.FromEnv()
	if !there {
		return errors.New("no panel runs on this stand: NETSTAND_PANEL is not set")
	}
	files := make([]string, 2)
	for i, name := range args[1:] {
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		files[i] = string(raw)
	}
	client, err := panelapi.Login(ctx, site)
	if err != nil {
		return err
	}
	card, err := client.InstallLocal(ctx, files[0], files[1])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, card.IID)
	return err
}
