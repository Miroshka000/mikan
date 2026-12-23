//go:build !unix

package relay

import "errors"

// child is the process of the application, which only a container has.
type child struct {
	done chan struct{}
	code int
}

func startChild([]string) (*child, error) {
	return nil, errors.New("the relay starts an application on Linux alone")
}

func (c *child) end(<-chan struct{}) {}
