// Package redact keeps the credentials of an addon out of what the SDK prints: its journal, its
// errors and whatever an author dumps with fmt, log/slog or encoding/json.
package redact

import (
	"fmt"
	"io"
	"regexp"
)

const mask = "[redacted]"

// Secret is a credential. Every way Go prints a value gives the mask; string(s) is the value,
// for the one header it goes into.
type Secret string

// Format implements fmt.Formatter for every verb, %#v and %x included.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, mask) }

// MarshalText is what encoding/json and log/slog write.
func (Secret) MarshalText() ([]byte, error) { return []byte(mask), nil }

// tokens are the credentials the panel and the host give an addon: mab_, mat_ and mbt_.
var tokens = regexp.MustCompile(`m(ab|at|bt)_[A-Za-z0-9_-]+`)

// Text is s without the credentials in it: what an author's handler says in an error goes to the
// journal through it.
func Text(s string) string { return tokens.ReplaceAllString(s, mask) }
