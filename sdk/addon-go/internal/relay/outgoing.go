package relay

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	apiPrefix = "/api/v1/"
	// requestMax is the panel's limit on the body of a request.
	requestMax = 1 << 20

	headerKey         = "Idempotency-Key"
	headerInteraction = "Mikan-Interaction"
	headerAPI         = "Mikan-Api"
	ownHeaders        = "Mikan-"
)

// passedOn are the headers of the application the panel gets, with those of ownHeaders. So neither
// a credential nor what a proxy or a browser adds is ever among them.
var passedOn = []string{"Accept-Language", "Content-Type", headerKey, "If-Match", "If-None-Match"}

// keptBack are the headers of the panel's answer that are of the connection to it, and Set-Cookie:
// the relay gives the application no session.
var keptBack = []string{"Connection", "Content-Length", "Keep-Alive", "Proxy-Authenticate", "Set-Cookie", "Trailer", "Transfer-Encoding", "Upgrade"}

// outgoing passes the calls of the application on to the panel with the token of the addon.
type outgoing struct {
	panel   *transport.Transport
	session *session.Session
	items   *items
	called  func() // by each call
	log     *slog.Logger
}

// refusal is an answer of the relay itself, a problem as the panel's are.
type refusal struct {
	Status int    `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

func (o *outgoing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.called()
	call, no := o.callOf(w, r)
	if no != nil {
		o.log.Warn("a call of the application is not passed on", "method", r.Method, "code", no.Detail)
		no.write(w)
		return
	}
	resp, err := o.panel.Do(r.Context(), call)
	var p *transport.Problem
	switch {
	case errors.As(err, &p):
		resp = &p.Answer
	case r.Context().Err() != nil:
		return // the application does not wait any more
	case err != nil:
		o.log.Warn("the panel does not answer a call of the application", "op", call.Op, "reason", err)
		unavailable(err).write(w)
		return
	}
	for name, values := range resp.Header {
		if !slices.Contains(keptBack, name) {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write(resp.Body)
}

// callOf is the call of the panel for r.
func (o *outgoing) callOf(w http.ResponseWriter, r *http.Request) (*transport.Call, *refusal) {
	path := r.URL.EscapedPath()
	segments, no := segmentsOf(r.URL)
	if no != nil {
		return nil, no
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, requestMax))
	if err != nil {
		return nil, &refusal{http.StatusRequestEntityTooLarge, "The body is over the limit or is cut", string(addonauth.CodeBodyTooLarge), "The panel takes up to 1 MiB"}
	}
	op := operationOf(r.Method, segments)
	c := &transport.Call{Op: op.ID, Method: r.Method, Path: path, Header: http.Header{}, Body: body, Rate: transport.Rate(op.Rate),
		Repeat: transport.Harmless(r.Method, transport.Rate(op.Rate), op.Idempotency, r.Header, r.URL.Query())}
	if r.URL.RawQuery != "" {
		c.Path += "?" + r.URL.RawQuery
	}
	for name, values := range r.Header {
		if slices.Contains(passedOn, name) || strings.HasPrefix(name, ownHeaders) {
			c.Header[name] = values
		}
	}
	if no := o.setItem(c.Header, op); no != nil {
		return nil, no
	}
	if _, err := o.session.Token(r.Context()); err != nil { // waits for the first session
		return nil, unavailable(err)
	}
	if c.Header.Get(headerAPI) == "" {
		c.Header.Set(headerAPI, o.session.State().AddonAPI)
	}
	return c, nil
}

// setItem puts what the SDK sends for the item a call is made for: its id, its interaction and, for
// an operation that takes one, the key. What the application has put itself stays.
func (o *outgoing) setItem(h http.Header, op *api.Operation) *refusal {
	call, live := item.Outside(), false
	if tag := h.Get(headerItem); tag != "" {
		var ok bool
		if call, live, ok = o.items.of(tag); !ok {
			return &refusal{http.StatusBadRequest, "Mikan-Item is not one of the relay", "relay_item",
				"Give the header Mikan-Item back as it came with the item, or set Idempotency-Key yourself: upd:<update_id>:<n> for an update of the bot"}
		}
		h.Set(headerItem, call.ID())
	}
	// The interaction of an item answered already may have ended, and only refuse a call that goes
	// without one.
	if itx := call.Interaction(); itx != "" && h.Get(headerInteraction) == "" && (op.Interaction || live && op.Scope != "") {
		h.Set(headerInteraction, itx)
	}
	if op.Idempotency && h.Get(headerKey) == "" {
		h.Set(headerKey, call.Key(op.Event))
	}
	return nil
}

// segmentsOf are the segments of the path after /api/v1/, or why it is not passed on. A segment may
// have an escaped slash, as a key of the KV does.
func segmentsOf(u *url.URL) ([]string, *refusal) {
	bad := &refusal{http.StatusBadRequest, "The path is not one of the panel's API", "relay_path", "Call " + apiPrefix + "…, without empty segments, . and .."}
	rest, ours := strings.CutPrefix(u.EscapedPath(), apiPrefix)
	if !ours || u.Host != "" {
		return nil, bad
	}
	segments := strings.Split(rest, "/")
	for i, escaped := range segments {
		plain, err := url.PathUnescape(escaped)
		if err != nil || plain == "" {
			return nil, bad
		}
		// The panel routes by the escaped path; the parts of a segment are looked at in case
		// something before it does not.
		for part := range strings.SplitSeq(strings.ReplaceAll(plain, `\`, "/"), "/") {
			if part == "." || part == ".." {
				return nil, bad
			}
		}
		segments[i] = plain
	}
	if closed(segments, strings.Contains(rest, "%")) {
		return nil, &refusal{http.StatusForbidden, "The relay does this itself", "relay_closed", "The session, the polls, the acks and the answers to items are the relay's: answer the request it makes"}
	}
	return segments, nil
}

// closed tells the calls of the protocol, which are the relay's own: the application would get the
// token or take the items from under it. It may extend a lease.
func closed(segments []string, escaped bool) bool {
	whole := strings.Split(strings.ToLower(strings.Join(segments, "/")), "/")
	whole = slices.DeleteFunc(whole, func(part string) bool { return part == "" })
	if len(whole) < 2 || whole[0] != "addon" {
		return false
	}
	switch whole[1] {
	case "session":
		return true
	case "inbox":
		return escaped || len(whole) != 4 || whole[3] != "extend"
	}
	return false
}

// route is an operation by the segments of its path; "" stands for a parameter.
type route struct {
	op       *api.Operation
	segments []string
	params   int
}

// routes are the operations by method and the number of segments.
var routes = func() map[string][]route {
	out := map[string][]route{}
	for _, op := range api.Operations() {
		r := route{op: &op, segments: strings.Split(strings.TrimPrefix(op.Path, apiPrefix), "/")}
		for i, s := range r.segments {
			if strings.HasPrefix(s, "{") {
				r.segments[i] = ""
				r.params++
			}
		}
		out[shape(op.Method, len(r.segments))] = append(out[shape(op.Method, len(r.segments))], r)
	}
	return out
}()

func (r *route) fits(path []string) bool {
	for i, s := range r.segments {
		if s != "" && s != path[i] {
			return false
		}
	}
	return true
}

func shape(method string, segments int) string { return method + " " + strconv.Itoa(segments) }

// operationOf is the operation of a path, the one with the fewest parameters of several. The panel
// may be newer than the table: what it does not have is passed on without a key and goes once.
func operationOf(method string, segments []string) *api.Operation {
	best := route{op: &api.Operation{Method: method}, params: len(segments) + 1}
	for _, r := range routes[shape(method, len(segments))] {
		if r.params < best.params && r.fits(segments) {
			best = r
		}
	}
	return best.op
}

func unavailable(err error) *refusal {
	no := &refusal{http.StatusBadGateway, "The panel does not answer", "panel_unavailable", ""}
	var fatal *session.Fatal
	if errors.As(err, &fatal) {
		no.Status, no.Title, no.Hint = http.StatusServiceUnavailable, "The panel refuses the addon: "+fatal.Code, fatal.Hint
	}
	return no
}

func (no *refusal) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(no.Status)
	_ = json.NewEncoder(w).Encode(no)
}
