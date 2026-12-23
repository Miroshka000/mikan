package main

import _ "embed"

// manifestJSON is the manifest of the bot, whose ref, version and range of the addon API the program
// says of itself. The digest, the publisher's key and the commit are zeros: the catalog fills them in
// once the image is built.
//
//go:embed mikan.addon.json
var manifestJSON []byte
