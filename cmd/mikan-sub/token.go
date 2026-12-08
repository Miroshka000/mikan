package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// maxTokenFile bounds the file of the relay's key: a key is one short line.
const maxTokenFile = 4 << 10

// relayToken is the panel's Subscriptions key the relay signs in with: the file
// MIKAN_SUB_TOKEN_FILE names (the installer mounts it read-only, so docker inspect does not
// show the key), else MIKAN_SUB_TOKEN, where installers before it put the key. The file wins
// when both are set: an environment file left from before may hold a key since replaced.
func relayToken(getenv func(string) string) (string, error) {
	path := getenv("MIKAN_SUB_TOKEN_FILE")
	if path == "" {
		return getenv("MIKAN_SUB_TOKEN"), nil
	}
	// Stat first: opening a FIFO or a device would wait or read without end.
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("MIKAN_SUB_TOKEN_FILE: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxTokenFile {
		return "", fmt.Errorf("MIKAN_SUB_TOKEN_FILE: %s is not a file of at most %d bytes", path, maxTokenFile)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("MIKAN_SUB_TOKEN_FILE: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFile+1))
	if err != nil {
		return "", fmt.Errorf("MIKAN_SUB_TOKEN_FILE: %w", err)
	}
	if len(raw) > maxTokenFile {
		return "", fmt.Errorf("MIKAN_SUB_TOKEN_FILE: %s is larger than %d bytes", path, maxTokenFile)
	}
	return strings.TrimSpace(string(raw)), nil
}
