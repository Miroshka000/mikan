//go:build linux && cgo && !netgo

package main

// hasLibc says that a lookup without PreferGo is the C library's getaddrinfo. Go's own resolver
// steps in for it in a build without cgo, and says nothing of that.
const hasLibc = true
