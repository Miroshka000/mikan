// Package uirpc makes an HTTP request of a call from an addon's page (ui.rpc, spec §8.6, §12.6),
// for the handlers of a web framework: PageRPC of the SDK and the relay. The page is in the
// browser of an admin, so its path is not to be trusted: it must not reach what the relay serves
// under /mikan/, however it is spelled.
package uirpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	// methodHTTP is the method of a call that is a request itself: panel.fetch() sends it.
	methodHTTP = "http"
	pathMax    = 1024
	// reserved is the first segment of the relay's own paths.
	reserved = "mikan"
)

// The headers that carry the context the panel gives the call. A page sets none.
const (
	HeaderPage     = "Mikan-Page"
	HeaderAdminRef = "Mikan-Admin-Ref"
	HeaderRole     = "Mikan-Role"
)

var (
	// ErrBody is a call that is not {method, params} of inbox.yaml.
	ErrBody = errors.New("ui.rpc: the call is not a method with its params")
	// ErrPath is a path a page may not ask for.
	ErrPath = errors.New("ui.rpc: the path is not one a page may ask for")
	// ErrMethod is an HTTP method a page may not use.
	ErrMethod = errors.New("ui.rpc: the HTTP method is not one a page may use")
)

var (
	callNames   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	httpMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
)

// Context is ctx of an item ui.rpc: which page calls and who opened it, by the panel's word.
type Context struct {
	Page   string `json:"page"`
	Caller struct {
		AdminRef string `json:"admin_ref"`
		Role     string `json:"role"`
		Lang     string `json:"lang"`
	} `json:"caller"`
}

// Request is the request of an item ui.rpc by its ctx and body: the one the call spells out when
// its method is http, or else POST /<method> with the params as its body.
func Request(ctx context.Context, itemCtx, itemBody json.RawMessage) (*http.Request, error) {
	var call struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(itemBody, &call) != nil || !callNames.MatchString(call.Method) {
		return nil, ErrBody
	}
	method, target, body := http.MethodPost, "/"+call.Method, call.Params
	if call.Method == methodHTTP {
		var asked struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body"`
		}
		if json.Unmarshal(call.Params, &asked) != nil {
			return nil, ErrBody
		}
		method, target, body = asked.Method, asked.Path, asked.Body
	}
	if !slices.Contains(httpMethods, method) {
		return nil, ErrMethod
	}
	if !safePath(target) {
		return nil, ErrPath
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, ErrPath
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, setContext(req.Header, itemCtx)
}

func setContext(h http.Header, raw json.RawMessage) error {
	var c Context
	if len(raw) > 0 && json.Unmarshal(raw, &c) != nil {
		return ErrBody
	}
	for name, value := range map[string]string{HeaderPage: c.Page, HeaderAdminRef: c.Caller.AdminRef, HeaderRole: c.Caller.Role, "Accept-Language": c.Caller.Lang} {
		if value != "" {
			h.Set(name, value)
		}
	}
	return nil
}

// safePath tells a path every router reads the same: visible ASCII from one slash, with no dot
// segments, no escaped slash, backslash, dot or percent, which one router decodes before it
// routes and another does not, and not the relay's own. A query may follow it.
func safePath(target string) bool {
	if len(target) > pathMax || strings.ContainsFunc(target, func(r rune) bool { return r < '!' || r > '~' }) {
		return false
	}
	path, _, _ := strings.Cut(target, "?")
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(target, `\#`) {
		return false
	}
	escaped := strings.ToLower(path)
	for _, denied := range []string{"%2f", "%5c", "%2e", "%25"} {
		if strings.Contains(escaped, denied) {
			return false
		}
	}
	decoded, err := url.PathUnescape(path)
	if err != nil || strings.ContainsFunc(decoded, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return false
	}
	first := ""
	for segment := range strings.SplitSeq(decoded[1:], "/") {
		// The servers of Java drop what follows a semicolon before they route: to them /..;/ is /../.
		name, _, _ := strings.Cut(segment, ";")
		if name = strings.TrimSpace(name); name == "." || name == ".." {
			return false
		}
		if first == "" {
			first = name
		}
	}
	// Some routers fold the case of a path and merge its slashes.
	return !strings.EqualFold(first, reserved)
}
