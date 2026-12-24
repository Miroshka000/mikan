// Package cli is the commands of mikan-addon (spec §13.4). A command is a file of the package and
// a line of commands.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/relay"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
)

// The exit codes of mikan-addon.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2 // the command line is wrong
)

// App is what the commands work with besides the files of the project.
type App struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Keys is the key store of the operating system.
	Keys *keystore.Store
	Now  func() time.Time
	// Tool runs docker, git and gh.
	Tool toolFunc
	// Version is that of this mikan-addon, and so of the SDKs released with it.
	Version string
}

// OS is the App of the process. version is that of a released binary, "" for the one Go knows.
func OS(version string) *App {
	if version == "" {
		version = session.ModuleVersion()
	}
	return &App{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Keys: keystore.System(), Now: time.Now, Tool: runTool, Version: version}
}

// say prints a line of a command's result.
func (a *App) say(format string, args ...any) { _, _ = fmt.Fprintf(a.Stdout, format+"\n", args...) }

// command is a command of mikan-addon or, as key has, of a group.
type command struct {
	name string
	// args is the form of what follows the name, for its help.
	args    string
	summary string
	run     func(ctx context.Context, a *App, args []string) error
}

// commands are in the order of an addon's way: its key, its project, its version, its release, a new key; then its work.
var commands = []command{
	{"key", "new|import|show|export", "the publisher's key in the key store of this computer", runKey},
	{"init", "--lang go|ts|py --template holder|page|events [--local] [--image IMAGE] [--dir DIR] <ns>/<name>", "make the project of a new addon: its manifest, code, Dockerfile and release workflow", runInit},
	{"pack", "[--dir DIR] [--ui DIR] [--platform LIST]", "build the pages and the image, push it and write its digest into mikan.addon.json", runPack},
	{"sign", "[--dir DIR] [--key-file FILE] [--check]", "sign mikan.addon.json, or check its signature", runSign},
	{"publish", "[--dir DIR] [--check] [--same-image]", "make the release of the signed version on GitHub and list what the registry reviews by hand", runPublish},
	{"rotate", "[--dir DIR] [--key-file FILE --new-key-file FILE] [--again]", "change the publisher's key: the old one signs the new one", runRotate},
	{"relay", relay.Args, "put an application with an HTTP server behind the SDK, in the container of the addon", runRelay},
	{"version", "", "print the version of this mikan-addon, which the SDKs released with it have too", runVersion},
}

// usageError is a command line the command does not take.
type usageError struct{ reason string }

func (e *usageError) Error() string { return e.reason }

// Main runs the command of args and gives the exit code of the process.
func Main(ctx context.Context, args []string, a *App) int {
	err := refuseKeyText(args)
	if err == nil {
		err = dispatch(ctx, a, "mikan-addon", commands, args)
	}
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	var told *exitError
	if errors.As(err, &told) {
		return told.code
	}
	_, _ = fmt.Fprintf(a.Stderr, "mikan-addon: %v\n", err)
	var usage *usageError
	if errors.As(err, &usage) {
		return exitUsage
	}
	return exitFailed
}

// refuseKeyText refuses a command line with a private key in it before anything repeats an
// argument: package flag, a file that is not there, a name that is none.
func refuseKeyText(args []string) error {
	if slices.ContainsFunc(args, keystore.IsKeyText) {
		return &usageError{keystore.ErrKeyInPlace.Error()}
	}
	return nil
}

// dispatch runs the one of list that args names; prefix is what stands before it in the line.
func dispatch(ctx context.Context, a *App, prefix string, list []command, args []string) error {
	if len(args) == 0 {
		return &usageError{"no command; " + prefix + " help lists them"}
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		a.say("Usage:")
		for _, c := range list {
			a.say("  %s %s %s\n      %s", prefix, c.name, c.args, c.summary)
		}
		return nil
	}
	for _, c := range list {
		if c.name == args[0] {
			return c.run(ctx, a, args[1:])
		}
	}
	return &usageError{fmt.Sprintf("no command %q; %s help lists them", args[0], prefix)}
}

// newFlags is the flag set of a command.
func (a *App) newFlags(name string) *flag.FlagSet {
	flags := flag.NewFlagSet("mikan-addon "+name, flag.ContinueOnError)
	flags.SetOutput(a.Stderr)
	return flags
}

// parse reads args into flags and gives the arguments after them, exactly those named in want.
func parse(flags *flag.FlagSet, args []string, want ...string) ([]string, error) {
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return nil, err
	case err != nil:
		return nil, &usageError{err.Error()}
	}
	if flags.NArg() != len(want) {
		return nil, &usageError{fmt.Sprintf("%s takes after its flags: %q", flags.Name(), want)}
	}
	return flags.Args(), nil
}
