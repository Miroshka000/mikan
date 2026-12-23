//go:build darwin || linux

package keystore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// toolTimeout lets a person unlock the store in the window its tool opens.
const toolTimeout = 2 * time.Minute

// runTool runs a tool of the operating system with stdin and gives what it printed and its exit
// code. An error is that the tool did not run to its end. Whoever puts a key into stdin keeps
// stderr out of errors: a tool may repeat its input there.
func runTool(stdin, name string, args ...string) (stdout, stderr string, code int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: the tool is named in its store_*.go.
	cmd.Env = Environ()
	cmd.Stdin = strings.NewReader(stdin)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", "", 0, fmt.Errorf("%w: %s has not answered in %s", ErrUnavailable, name, toolTimeout)
	case errors.As(err, &exit) && exit.Exited():
		return out.String(), firstLine(errs.String()), exit.ExitCode(), nil
	case err != nil:
		return "", "", 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return out.String(), firstLine(errs.String()), 0, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}
