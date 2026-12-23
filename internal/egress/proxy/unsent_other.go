//go:build !linux

package proxy

import "net"

// The proxy runs on Linux; elsewhere (a developer's machine) this is not known.
func unsent(net.Conn) bool { return false }
