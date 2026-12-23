package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
)

// toolWait is how long the output of a tool that has ended or been stopped is waited for: a child
// of its own may hold the pipe.
const toolWait = 5 * time.Second

// toolFunc runs a program in dir and gives what it printed. Its progress goes to progress; with
// none it goes into the error of a program that fails, a *toolError.
type toolFunc func(ctx context.Context, dir string, progress io.Writer, name string, args ...string) (stdout string, err error)

// toolError is a program that has not come to a good end.
type toolError struct {
	name, stderr string
	err          error
}

func (e *toolError) Error() string {
	if e.stderr == "" {
		return fmt.Sprintf("%s: %v", e.name, e.err)
	}
	return fmt.Sprintf("%s: %v: %s", e.name, e.err, e.stderr)
}

func (e *toolError) Unwrap() error { return e.err }

func runTool(ctx context.Context, dir string, progress io.Writer, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: the callers name docker, git and gh.
	cmd.Dir = dir
	cmd.Env = keystore.Environ()
	cmd.WaitDelay = toolWait
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if progress != nil {
		cmd.Stderr = progress
	}
	// ErrWaitDelay is of a program that has done its work and left a child with the pipe.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			err = errors.New("it is not installed, or not in PATH")
		}
		return "", &toolError{name: name, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return stdout.String(), nil
}
