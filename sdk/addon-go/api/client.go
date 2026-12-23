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
// answer as it is, or nil when it does not matter. An error is an *Error when the panel refused
// the call; ErrScope, ErrUnsupported and ErrKey when it was not made.
func (c *Client) Do(ctx context.Context, op *Operation, r Request, out any) error {
	call, err := callOf(ctx, op, r)
	if err != nil {
		return fmt.Errorf("%s: %w", op.ID, err)
	}
	if _, err := c.session.Token(ctx); err != nil { // waits for the first session
		return errorOf(op, err)
	}
	state := c.session.State()
	if !state.Speaks(op.Since) {
		return fmt.Errorf("%s: %w: it takes addon-api %s", op.ID, ErrUnsupported, op.Since)
	}
	for _, scope := range scopesOf(op, call.Body) {
		if !state.Grants(scope) {
			return fmt.Errorf("%s: %w: %s", op.ID, ErrScope, scope)
		}
		if state.ByEvent(scope) && namesEvent(ctx, op) {
			return fmt.Errorf("%s: %w: %s", op.ID, ErrKey, scope)
		}
	}
	call.Header.Set(headerAPI, state.AddonAPI)
	resp, err := c.transport.Do(ctx, call)
	if err != nil {
		return errorOf(op, err)
	}
	c.noteDeprecated(op, resp.Header)
	if err := read(resp, out); err != nil {
		return fmt.Errorf("%s: %w", op.ID, err)
	}
	return nil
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

// read decodes an answer into out. An answer that is not what the operation gives is an error and
// never an empty value; the error does not quote it.
func read(resp *transport.Response, out any) error {
	switch out := out.(type) {
	case nil:
		return nil
	case *Raw:
		out.Header, out.Body = resp.Header, resp.Body
		return nil
	}
	if resp.Status == http.StatusNoContent {
		return errors.New("the panel answered without a body")
	}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || (kind != "application/json" && !strings.HasSuffix(kind, "+json")) {
		return errors.New("the panel's answer is not JSON")
	}
	err = json.Unmarshal(resp.Body, out)
	var field *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &field):
		return fmt.Errorf("the panel's answer has another type in the field %q", field.Field)
	}
	return errors.New("the panel's answer is cut or is no JSON")
}
