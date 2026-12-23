//go:build unix

package relay

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// signalled is what a shell adds to the number of the signal that ended a process.
const signalled = 128

// child is the process of the application. The relay is the first process of the container, so it
// passes the signals on and takes the exit code of every process the application leaves behind.
type child struct {
	process *os.Process
	done    chan struct{}
	code    int // once done is closed
}

func startChild(command []string) (*child, error) {
	program, err := exec.LookPath(command[0])
	if err != nil {
		return nil, err
	}
	process, err := os.StartProcess(program, command, &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return nil, err
	}
	c := &child{process: process, done: make(chan struct{}), code: exitFailed}
	go c.reap()
	go c.passSignals()
	return c, nil
}

// reap waits for the processes of the relay until the application's own ends. Nothing else in the
// relay starts one.
func (c *child) reap() {
	defer close(c.done)
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, 0, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
		case err != nil:
			return
		case pid == c.process.Pid && status.Signaled():
			c.code = signalled + int(status.Signal())
			return
		case pid == c.process.Pid && status.Exited():
			c.code = status.ExitStatus()
			return
		}
	}
}

// passSignals passes on those that do not end the relay.
func (c *child) passSignals() {
	got := make(chan os.Signal, 1)
	signal.Notify(got, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2)
	defer signal.Stop(got)
	for {
		select {
		case s := <-got:
			_ = c.process.Signal(s)
		case <-c.done:
			return
		}
	}
}

// end asks the application to stop and kills it once overtime is closed.
func (c *child) end(overtime <-chan struct{}) {
	_ = c.process.Signal(syscall.SIGTERM)
	select {
	case <-c.done:
	case <-overtime:
		_ = c.process.Kill()
		<-c.done
	}
}
