package cli

import "context"

// runVersion prints the version alone, for whatever reads it.
func runVersion(_ context.Context, a *App, args []string) error {
	if _, err := parse(a.newFlags("version"), args); err != nil {
		return err
	}
	a.say("%s", a.Version)
	return nil
}
