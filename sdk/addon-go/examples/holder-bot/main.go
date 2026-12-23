// Command holder-bot is an example of an addon of the Mikan panel that runs the service's bot: the
// menu, the purchases and the notices, on the Go SDK.
package main

import (
	"context"
	_ "embed"
	"os"

	"github.com/Miroshka000/mikan/sdk/addon-go"
)

//go:embed mikan.addon.json
var manifestJSON []byte

func main() {
	if addon.SelfCheck(manifestJSON) {
		return
	}
	if newHolder().addon.Run(context.Background()) != nil {
		os.Exit(1) // Run has written the reason to stderr, where the admin finds it
	}
}
