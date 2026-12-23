package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// Operation is an operation of the addon API as its contract marks it.
type Operation struct {
	ID, Method, Path string // Path has its parameters in braces: /api/v1/users/{id}
	Scope            string // "" for an operation any addon may call
	// BodyScopes are the fields of the body another scope opens. A call takes the scope of each it
	// sets, and Scope only when it sets a field besides.
	BodyScopes  map[string]string
	Since       string // the minor of the addon API that added it
	Rate        string // protocol, read or "": how the panel counts it
	Idempotency bool   // it takes an Idempotency-Key
	Interaction bool   // it takes the interaction of a subscriber
	Event       bool   // its scope takes the selector event
}

// Request is what a call gives its operation: the values of the path's parameters in order, the
// query, and the body, which is JSON unless it is a []byte.
type Request struct {
	Path   []string
	Query  url.Values
	Header http.Header // of the operation alone, such as If-Match
	Body   any
}

// Raw takes an answer as it is, with its headers: Do fills one given as out.
type Raw struct {
	Header http.Header
	Body   []byte
}

const (
	headerIdempotencyKey = "Idempotency-Key"
	headerInteraction    = "Mikan-Interaction"
	headerItem           = "Mikan-Item"
	headerAPI            = "Mikan-Api"
	headerIfMatch        = "If-Match"

	queryIfAbsent = "if_absent"

	// keyMax is the panel's limit on an Idempotency-Key.
	keyMax = 255
)

type keyName struct{}

// WithKey names the key of the calls made with the context: evt:<id>:<name> in the handler of an
// event. Without it the calls of a handler are numbered in the order they are made, which
// parallel ones do not keep. One name is one action: give each call its own.
//
// Outside of an item the key is run:<name>, and the name is of the whole installation: a call
// repeated under it within a day gets the answer of the first and does nothing more, so put into
// it what makes the action one, such as its date. Without a name each such call has a key of its
// own, and the author who repeats one does it twice.
//
// A call of a scope granted with the selector event takes no name: ErrKey. The panel opens the
// object of an event to the number 0 alone.
func WithKey(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, keyName{}, name)
}

// names keeps a key's tail apart from the numbers, one of which opens the object of an event.
var names = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)

// keyOf is the Idempotency-Key of a call of op made with ctx.
func keyOf(ctx context.Context, op *Operation) (string, error) {
	name, named := ctx.Value(keyName{}).(string)
	if named && !names.MatchString(name) {
		return "", errors.New("the name of WithKey is a letter or _ and up to 63 of A-Z a-z 0-9 _ . -")
	}
	current := item.From(ctx)
	var key string
	switch {
	case named && current == nil:
		key = item.NamedOutside(name)
	case named:
		key = current.Named(name)
	case current == nil:
		key = item.Outside(newRun()).Key(op.Event)
	default:
		key = current.Key(op.Event)
	}
	if len(key) > keyMax || strings.ContainsFunc(key, func(r rune) bool { return r < '!' || r > '~' }) {
		return "", errors.New("the id of the item makes no Idempotency-Key")
	}
	return key, nil
}

// namesEvent tells a call of op whose key ctx names while an event is handled.
func namesEvent(ctx context.Context, op *Operation) bool {
	_, named := ctx.Value(keyName{}).(string)
	current := item.From(ctx)
	return op.Idempotency && named && current != nil && current.IsEvent()
}

// newRun is the id of a call outside of any item, which nothing brings again.
func newRun() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails (crypto/rand)
	return hex.EncodeToString(b[:])
}

// callOf is the request of op for r, less what the session adds.
func callOf(ctx context.Context, op *Operation, r Request) (*transport.Call, error) {
	path, err := pathOf(op.Path, r.Path)
	if err != nil {
		return nil, err
	}
	if len(r.Query) > 0 {
		path += "?" + r.Query.Encode()
	}
	c := &transport.Call{Op: op.ID, Method: op.Method, Path: path, Header: r.Header.Clone(), Rate: transport.Rate(op.Rate), Repeat: repeats(op, r)}
	if c.Header == nil {
		c.Header = http.Header{}
	}
	if c.Body, c.ContentType, err = bodyOf(r.Body); err != nil {
		return nil, err
	}
	if current := item.From(ctx); current != nil {
		if id := current.ID(); id != "" {
			c.Header.Set(headerItem, id)
		}
		// A grant by the selector subject reads it too, though its operation does not ask for one.
		if itx := current.Interaction(); itx != "" && (op.Interaction || op.Scope != "") {
			c.Header.Set(headerInteraction, itx)
		}
	}
	if op.Idempotency {
		key, err := keyOf(ctx, op)
		if err != nil {
			return nil, err
		}
		c.Header.Set(headerIdempotencyKey, key)
	}
	return c, nil
}

// repeats tells a call that may go again when nobody knows whether the panel did it: a read, one
// with a key, one of the protocol, and a write that sets the same value whatever was before. A
// counter would count twice, and a conditional write would refuse what it wrote itself.
func repeats(op *Operation, r Request) bool {
	switch {
	case op.Idempotency, op.Rate == string(transport.RateProtocol):
		return true
	case op.Method == http.MethodGet, op.Method == http.MethodHead:
		return true
	case op.Method == http.MethodPut, op.Method == http.MethodDelete:
		return r.Header.Get(headerIfMatch) == "" && !r.Query.Has(queryIfAbsent)
	}
	return false
}

// pathOf fills the parameters of an operation's path, each one segment whatever it holds.
func pathOf(template string, values []string) (string, error) {
	var b strings.Builder
	rest := template
	for _, value := range values {
		before, after, found := strings.Cut(rest, "{")
		_, tail, closed := strings.Cut(after, "}")
		if !found || !closed {
			return "", fmt.Errorf("%d values for the path %s", len(values), template)
		}
		if value == "" || value == "." || value == ".." {
			return "", fmt.Errorf("an empty value, . and .. are no part of the path %s", template)
		}
		b.WriteString(before)
		b.WriteString(url.PathEscape(value))
		rest = tail
	}
	if strings.Contains(rest, "{") {
		return "", fmt.Errorf("%d values for the path %s", len(values), template)
	}
	b.WriteString(rest)
	return b.String(), nil
}

func bodyOf(body any) (raw []byte, contentType string, err error) {
	switch b := body.(type) {
	case nil:
		return nil, "", nil
	case []byte:
		return b, "application/octet-stream", nil
	}
	raw, err = json.Marshal(body)
	if err != nil {
		return nil, "", fmt.Errorf("the body is no JSON: %w", err)
	}
	return raw, "application/json", nil
}
