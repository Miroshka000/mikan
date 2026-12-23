// Command mikan-telegram is the official bot of mikan, the addon getmikan/telegram: the subscribers'
// menu, the shop and the notices. It runs next to the panel as any addon of the third version does,
// with the addon API and the panel's proxy of the Bot API and nothing else of the panel; the host
// gives it both addresses and the files of its credentials (sdk/addon-go).
package main

import (
	"context"
	"os"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

func main() {
	if addon.SelfCheck(manifestJSON) {
		return
	}
	if serve(context.Background()) != nil { // the SDK has written why
		os.Exit(1)
	}
}

// serve is the addon until ctx ends or the host stops it.
func serve(ctx context.Context, opts ...addon.Option) error {
	h, err := newHolder(addon.New(append([]addon.Option{addon.WithManifest(manifestJSON)}, opts...)...))
	if err != nil {
		return err
	}
	return h.app.Run(ctx)
}
