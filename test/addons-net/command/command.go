// Package command is what the programs of the addons network stand share as commands.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Main runs a program and ends it with the status that package report promises for what run
// came back with: 0, 2 for a command line it does not take, 1 for the rest.
func Main(name string, run func(ctx context.Context, args []string, stdout io.Writer) error) {
	err := run(context.Background(), os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
	}
	os.Exit(status(err))
}

func status(err error) int {
	switch {
	case err == nil:
		return 0
	case IsUsage(err):
		return 2
	}
	return 1
}

type usageError struct{ error }

// Usage marks err as the fault of the command line.
func Usage(err error) error { return usageError{err} }

// IsUsage reports whether err, or an error it wraps, was marked so.
func IsUsage(err error) bool {
	_, ok := errors.AsType[usageError](err)
	return ok
}

// List is a flag that may be given more than once.
type List []string

func (l *List) String() string { return strings.Join(*l, " ") }

// Set takes one more value.
func (l *List) Set(value string) error {
	*l = append(*l, value)
	return nil
}
