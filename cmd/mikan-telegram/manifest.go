package main

import _ "embed"

// manifestJSON is the manifest of the bot, whose ref, version and range of the addon API the program
// says of itself. What the catalog fills in once the image is built stands empty: the digest and the
// commit are zeros, and the publisher's key is that of the SDK's examples, as a key of zeros is none.
//
//go:embed mikan.addon.json
var manifestJSON []byte
