//go:build linux && (!cgo || netgo)

package main

// hasLibc: see libc_cgo.go.
const hasLibc = false
