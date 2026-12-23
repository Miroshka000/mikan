package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// Client calls the panel for an addon, an operation by the method of its area:
// c.Users.ExtendUser. It is safe for concurrent use.
type Client struct {
	Areas

	transport *transport.Transport
	session   *session.Session
	log       *slog.Logger
	warned    sync.Map // operationId of each deprecated operation in the journal already
}

// New is the client of a session; the SDK makes the one an addon uses.
func New(t *transport.Transport, s *session.Session, log *slog.Logger) *Client {
	c := &Client{transport: t, session: s, log: log}
	c.Areas = areasOf(c)
	return c
}

// Do calls op and reads its answer into out: a pointer JSON is decoded into, a *Raw for the
// answer as it is, or nil when it does not matter. A Silent operation may succeed and leave out as
// it was. An error is an *Error when the panel refused the call; ErrScope, ErrUnsupported and ErrKey
// when it was not made.
func (c *Client) Do(ctx context.Context, op *Operation, r Request, out any) error {
	_, err := c.do(ctx, op, r, out)
	return err
}

// do is Do, and tells whether there was an answer to read.
func (c *Client) do(ctx context.Context, op *Operation, r Request, out any) (answered bool, err error) {
	call, err := callOf(ctx, op, r)
	if err != nil {
		return false, fmt.Errorf("%s: %w", op.ID, err)
	}
	if _, err := c.session.Token(ctx); err != nil { // waits for the first session
		return false, errorOf(op, err)
	}
	state := c.session.State()
	if !state.Speaks(op.Since) {
		return false, fmt.Errorf("%s: %w: it takes addon-api %s", op.ID, ErrUnsupported, op.Since)
	}
	for _, scope := range scopesOf(op, call.Body) {
		if !state.Grants(scope) {
			return false, fmt.Errorf("%s: %w: %s", op.ID, ErrScope, scope)
		}
		if state.ByEvent(scope) && namesEvent(ctx, op) {
			return false, fmt.Errorf("%s: %w: %s", op.ID, ErrKey, scope)
		}
	}
	call.Header.Set(headerAPI, state.AddonAPI)
	resp, err := c.transport.Do(ctx, call)
	if err != nil {
		return false, errorOf(op, err)
	}
	c.noteDeprecated(op, resp.Header)
	if answered, err = read(op, resp, out); err != nil {
		return false, fmt.Errorf("%s: %w", op.ID, err)
	}
	return answered, nil
}

// noteDeprecated tells the author once that an operation he calls is going to go.
func (c *Client) noteDeprecated(op *Operation, h http.Header) {
	if h.Get("Deprecation") == "" {
		return
	}
	if _, known := c.warned.LoadOrStore(op.ID, true); !known {
		c.log.Warn("the addon calls an operation the panel is going to drop", "op", op.ID, "sunset", h.Get("Sunset"))
	}
}

// read decodes an answer of op into out; false: op succeeded without one. An answer that is not what
// the operation gives is an error and never an empty value; the error does not quote it.
func read(op *Operation, resp *transport.Response, out any) (answered bool, err error) {
	switch out := out.(type) {
	case nil:
		return true, nil
	case *Raw:
		out.Header, out.Body = resp.Header, resp.Body
		return true, nil
	}
	if resp.Status == http.StatusNoContent {
		if op.Silent {
			return false, nil
		}
		return false, errors.New("the panel answered without a body")
	}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (kind != "application/json" && !strings.HasSuffix(kind, "+json")) {
		return false, errors.New("the panel's answer is not JSON")
	}
	err = json.Unmarshal(resp.Body, out)
	var field *json.UnmarshalTypeError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &field):
		return false, fmt.Errorf("the panel's answer has another type in the field %q", field.Field)
	}
	return false, errors.New("the panel's answer is cut or is no JSON")
}
