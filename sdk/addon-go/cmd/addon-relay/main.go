// Command addon-relay is mikan-addon relay alone, for the image ghcr.io/getmikan/addon-relay
// (spec §12.6).
package main

import (
	"context"
	"os"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/relay"
)

// version is that of the image (Dockerfile), "" for a build by go install.
var version string

func main() { os.Exit(relay.Main(context.Background(), os.Args[1:], version, os.Stderr)) }
