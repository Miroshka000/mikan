// Command mikan-addon is the tool of an addon's author (spec §13.4): it holds the publisher's key,
// starts a project, builds a version, signs its manifest, makes its release and changes the key by a rotation.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// The second Ctrl+C ends the process whatever the command waits for.
	context.AfterFunc(ctx, stop)
	os.Exit(cli.Main(ctx, os.Args[1:], cli.OS()))
}
