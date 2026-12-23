package telegram

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Call is a call the bot made, as the journal keeps it. The token is not in it.
type Call struct {
	Method string
	// Body are the parameters, whichever way they came: JSON values as encoding/json reads
	// them, a form's as strings with the JSON ones (reply_markup, entities) read.
	Body map[string]any
	// Files are the parts of a multipart call by their names.
	Files map[string]Upload
	// Refused is the refusal the call got, nil: it was done.
	Refused *Refusal
}

// Upload is a file sent with a call.
type Upload struct {
	Name, ContentType string
	Data              []byte
}

// Str is a parameter that is text, "" without one.
func (c Call) Str(param string) string {
	v, _ := c.Body[param].(string)
	return v
}

// Int is a parameter that is a number, written as one or as its text.
func (c Call) Int(param string) int64 { return integer(c.Body[param]) }

func integer(v any) int64 {
	switch v := v.(type) {
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

// Count is how many calls the journal has.
func (s *Server) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// Calls are the calls after the first from ones.
func (s *Server) Calls(from int) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.since(from)
}

func (s *Server) since(from int) []Call {
	return append([]Call(nil), s.calls[min(from, len(s.calls)):]...)
}

// Until waits for the calls after the first from ones to satisfy ok and returns them; false,
// with those there are, when d has passed.
func (s *Server) Until(from int, d time.Duration, ok func([]Call) bool) ([]Call, bool) {
	var got []Call
	reached := s.wait(d, func() bool {
		got = s.since(from)
		return ok(got)
	})
	return got, reached
}

// Unknown are the methods called that the fake does not know, in order.
func (s *Server) Unknown() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.unknown...)
}

// Offsets are the offsets of every getUpdates so far.
func (s *Server) Offsets() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.offsets...)
}

// Idle waits for the bot to confirm every update there is: a bot that takes them one by one is
// done with them then. false when d has passed.
func (s *Server) Idle(d time.Duration) bool {
	return s.wait(d, func() bool { return len(s.updates) == 0 })
}

func (s *Server) record(call Call, refused *Refusal) {
	call.Refused = refused
	s.calls = append(s.calls, call)
	s.wake()
}

// jsonParams are the parameters a form carries as JSON.
var jsonParams = map[string]bool{"reply_markup": true, "reply_parameters": true, "entities": true, "caption_entities": true, "media": true,
	"link_preview_options": true, "commands": true, "menu_button": true, "prices": true, "message_ids": true, "allowed_updates": true, "scope": true}

// errBody is what Telegram says of a body it cannot read.
var errBody = errors.New("can't parse the request body")

// readCall reads a call's parameters: from the address, and from a JSON, a form or a multipart
// body.
func readCall(method string, body io.ReadCloser, r *http.Request) (Call, error) {
	call := Call{Method: method, Body: map[string]any{}}
	call.form(r.URL.Query())
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch kind {
	case "application/x-www-form-urlencoded":
		raw, err := io.ReadAll(body)
		if err != nil {
			return call, errBody
		}
		values, err := url.ParseQuery(string(raw))
		if err != nil {
			return call, errBody
		}
		call.form(values)
	case "multipart/form-data":
		// Read before call is copied for the return: the files and parameters go into it.
		err := call.multipart(body, r)
		return call, err
	default:
		if err := json.NewDecoder(body).Decode(&call.Body); err != nil && !errors.Is(err, io.EOF) {
			return call, errBody
		}
	}
	return call, nil
}

func (c *Call) form(values url.Values) {
	for name, v := range values {
		c.param(name, v[len(v)-1])
	}
}

func (c *Call) param(name, value string) {
	if jsonParams[name] {
		var v any
		if json.Unmarshal([]byte(value), &v) == nil {
			c.Body[name] = v
			return
		}
	}
	c.Body[name] = value
}

func (c *Call) multipart(body io.ReadCloser, r *http.Request) error {
	r.Body = body
	parts, err := r.MultipartReader()
	if err != nil {
		return errBody
	}
	c.Files = map[string]Upload{}
	for {
		p, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errBody
		}
		data, err := io.ReadAll(p)
		if err != nil {
			return errBody
		}
		if p.FileName() == "" {
			c.param(p.FormName(), string(data))
			continue
		}
		c.Files[p.FormName()] = Upload{Name: p.FileName(), ContentType: p.Header.Get("Content-Type"), Data: data}
	}
}

// String is the call in a test's failure: the method, the chat and the text.
func (c Call) String() string {
	var b strings.Builder
	b.WriteString(c.Method)
	if chat, ok := c.Body["chat_id"]; ok {
		if n := integer(chat); n != 0 {
			chat = n
		}
		fmt.Fprintf(&b, " to %v", chat)
	}
	if text := c.Str("text"); text != "" {
		fmt.Fprintf(&b, " %q", text)
	}
	if c.Refused != nil {
		fmt.Fprintf(&b, " (%d %s)", c.Refused.Code, c.Refused.Description)
	}
	return b.String()
}
