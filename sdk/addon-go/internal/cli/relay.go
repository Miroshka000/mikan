package cli

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/relay"
)

// exitError is the exit code of a command that has told its reason itself.
type exitError struct{ code int }

func (e *exitError) Error() string { return "the command has failed" }

func runRelay(ctx context.Context, a *App, args []string) error {
	if code := relay.Main(ctx, args, a.Version, a.Stderr); code != exitOK {
		return &exitError{code}
	}
	return nil
}
