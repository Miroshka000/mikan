package netfetch

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"golang.org/x/net/http/httpguts"

	"mikan/internal/egress"
)

const (
	headerAuthorization = "Authorization"
	headerContentType   = "Content-Type"
	formType            = "application/x-www-form-urlencoded"
	// slot is where the value goes in the texts of inject.header's format and inject.path.
	slot = "{}"
)

// hostDenied is a secret whose hosts lack the request's.
func hostDenied(name string) *Error {
	return &Error{Code: addonauth.CodeSecretHostDenied, Value: name}
}

// secretPointer is the JSON pointer of a secret's name in the request: of one whose value or
// inject does not fit, or that takes a place another has.
func secretPointer(i int) string { return "/secrets/" + strconv.Itoa(i) }

// place puts the secrets into the draft and gives every text that went out in place of one, the
// values themselves included: what the answer is searched for. A signature comes last, over
// everything else.
func (d *draft) place(named []Secret, now time.Time) ([]string, error) {
	var out []string
	signs := func(s *Secret) bool { return s.Inject != nil && s.Inject.SigV4 != nil }
	for _, last := range []bool{false, true} {
		for i := range named {
			s := &named[i]
			if signs(s) != last {
				continue
			}
			if s.Inject == nil || s.Value == "" || len(s.Value) > egress.SecretValueMaxBytes || s.short() && !s.Delivered {
				return nil, misplaced(secretPointer(i))
			}
			wire, err := d.inject(s.Inject, s.Value, now)
			if errors.Is(err, errUnfit) {
				return nil, misplaced(secretPointer(i))
			}
			if err != nil {
				return nil, err
			}
			if !s.short() {
				out = append(append(out, s.Value), wire...)
			}
		}
	}
	return out, nil
}

// errUnfit: the secret itself does not fit: its value, what the settings gave its inject, or the
// place, which another secret has.
var errUnfit = errors.New("netfetch: the secret does not fit its place")

// inject puts one value where in says and gives the other texts it went out as.
func (d *draft) inject(in *manifest.Inject, value string, now time.Time) ([]string, error) {
	switch {
	case in.Header != "":
		return nil, d.setHeader(in.Header, strings.Replace(in.Format, slot, value, 1))
	case in.Query != "":
		wire := percent(value)
		d.url.RawQuery = setParam(d.url.RawQuery, in.Query, wire)
		return []string{wire}, d.take("query " + in.Query)
	case in.Body != "":
		return d.setMember(in.Body, value)
	case in.Basic != nil:
		return d.setBasic(in.Basic.User.Const, value)
	case in.Path != "":
		return d.setSegment(in.Path, value)
	case in.Form != "":
		return d.setField(in.Form, value)
	case in.URL:
		return addressParts(value), d.take("url") // its place is taken by draft.address
	case in.SigV4 != nil:
		return d.signV4(in.SigV4, value, now)
	}
	return nil, errUnfit
}

// take marks a place as a secret's; it is errUnfit when another one has it.
func (d *draft) take(place string) error {
	if d.taken[place] {
		return errUnfit
	}
	d.taken[place] = true
	return nil
}

// setHeader sets a header that is a secret's alone.
func (d *draft) setHeader(name, value string) error {
	key := http.CanonicalHeaderKey(name)
	if written, ok := d.written[key]; ok {
		return misplaced(headerPointer(written))
	}
	if panelSets(name) || slices.Contains(egress.DroppedHeaders, strings.ToLower(name)) ||
		!httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
		return errUnfit
	}
	d.header[key] = []string{value}
	return d.take("header " + key)
}

// setBasic signs in as user with the value for the password.
func (d *draft) setBasic(user, value string) ([]string, error) {
	if user == "" || strings.Contains(user, ":") {
		return nil, errUnfit
	}
	pair := base64.StdEncoding.EncodeToString([]byte(user + ":" + value))
	return []string{strings.TrimRight(pair, "=")}, d.setHeader(headerAuthorization, "Basic "+pair)
}

// setSegment puts the value into the path, which starts with the text around it.
func (d *draft) setSegment(place, value string) ([]string, error) {
	if err := d.take("path"); err != nil {
		return nil, err
	}
	before, after, _ := strings.Cut(place, slot)
	before, after = wirePath(before), wirePath(after)
	rest, ok := strings.CutPrefix(d.url.EscapedPath(), before+after)
	if !ok {
		return nil, misplaced("/url")
	}
	// A value with two dots in a row could become a step up in the path.
	wire := strings.ReplaceAll(percent(value), "..", "%2E%2E")
	return []string{wire}, d.setPath(before + wire + after + rest)
}

// setPath sets the path as it goes on the wire.
func (d *draft) setPath(wire string) error {
	path, err := url.PathUnescape(wire)
	if err != nil {
		return errUnfit
	}
	d.url.Path, d.url.RawPath = path, wire
	if d.url.EscapedPath() != wire {
		return errUnfit
	}
	return nil
}

// wirePath is a part of a path as net/url puts it on the wire: a text of the manifest is compared
// with the request's path in one form.
func wirePath(s string) string {
	path, err := url.PathUnescape(s)
	if err != nil {
		return s
	}
	return (&url.URL{Path: path, RawPath: s}).EscapedPath()
}

// percent writes every byte of s but RFC 3986's unreserved ones as %XX.
func percent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// setField sets a field of an urlencoded body.
func (d *draft) setField(name, value string) ([]string, error) {
	if written, ok := d.written[headerContentType]; ok {
		if kind, _, err := mime.ParseMediaType(d.header.Get(headerContentType)); err != nil || kind != formType {
			return nil, misplaced(headerPointer(written))
		}
	} else {
		d.header.Set(headerContentType, formType)
	}
	wire := url.QueryEscape(value)
	d.body = []byte(setParam(string(d.body), name, wire))
	return []string{wire}, d.take("form " + name)
}

// setParam sets one parameter of a query or a form to a value already encoded: in place of the
// first of its name, and of the others of it none stays.
func setParam(pairs, name, value string) string {
	var out []string
	set := false
	for pair := range strings.SplitSeq(pairs, "&") {
		key, _, _ := strings.Cut(pair, "=")
		if key, err := url.QueryUnescape(key); err == nil && key == name {
			if set {
				continue
			}
			pair, set = url.QueryEscape(name)+"="+value, true
		}
		if pair != "" {
			out = append(out, pair)
		}
	}
	if !set {
		out = append(out, url.QueryEscape(name)+"="+value)
	}
	return strings.Join(out, "&")
}

// setMember adds the value to a JSON body as the member a pointer names. The object it goes into
// is there and has no such member yet; the rest of the body stays as the addon wrote it.
func (d *draft) setMember(pointer, value string) ([]string, error) {
	if err := d.take("body " + pointer); err != nil {
		return nil, err
	}
	path := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i, key := range path {
		path[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(key)
	}
	if start := bytes.TrimLeft(d.body, " \t\r\n"); len(start) == 0 || start[0] != '{' || !json.Valid(d.body) {
		return nil, misplaced("/body")
	}
	at, err := objectAt(json.NewDecoder(bytes.NewReader(d.body)), path)
	if err != nil || at < 0 {
		return nil, misplaced("/body")
	}
	quoted := jsonText(value)
	member := jsonText(path[len(path)-1]) + ":" + quoted
	if bytes.TrimLeft(d.body[at:], " \t\r\n")[0] != '}' {
		member += ","
	}
	d.body = slices.Concat(d.body[:at], []byte(member), d.body[at:])
	return []string{quoted[1 : len(quoted)-1]}, nil
}

var errMember = errors.New("netfetch: no place for the member")

// objectAt reads the next value of dec and gives the offset right behind the brace of the object
// that is to get the last key of path; -1 when nothing on the way leads there. The object must not
// have the key, nor any object on the way the same one twice: a host might read the other.
func objectAt(dec *json.Decoder, path []string) (int, error) {
	open, err := dec.Token()
	if err != nil {
		return -1, err
	}
	at := -1
	if open == json.Delim('{') && len(path) == 1 {
		at = int(dec.InputOffset())
	} else if open != json.Delim('{') && open != json.Delim('[') {
		return -1, nil // a text or a number: nothing in it to go into
	}
	for i := 0; dec.More(); i++ {
		key := strconv.Itoa(i)
		if open == json.Delim('{') {
			name, err := dec.Token()
			if err != nil {
				return -1, err
			}
			key, _ = name.(string)
		}
		if key != path[0] {
			var skipped json.RawMessage
			if err := dec.Decode(&skipped); err != nil {
				return -1, err
			}
			continue
		}
		if at >= 0 || len(path) == 1 {
			return -1, errMember
		}
		if at, err = objectAt(dec, path[1:]); err != nil {
			return -1, err
		}
	}
	_, err = dec.Token() // the closing one
	return at, err
}

// jsonText is s as a text of JSON, with no more escapes than it needs.
func jsonText(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""` // a string always encodes
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// addressParts are the parts of a secret address a server may give back on their own: segments of
// the path and values of the query, as they are written and as they read, each long enough to
// cut out (egress.RedactPartMin).
func addressParts(address string) []string {
	u, err := url.Parse(address)
	if err != nil {
		return nil
	}
	parts := strings.Split(u.EscapedPath(), "/")
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		name, value, named := strings.Cut(pair, "=")
		if !named {
			value = name // ?token
		}
		parts = append(parts, value)
		if read, err := url.QueryUnescape(value); err == nil {
			parts = append(parts, read)
		}
	}
	var out []string
	add := func(part string) {
		if utf8.RuneCountInString(part) >= egress.RedactPartMin && !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	for _, part := range parts {
		add(part)
		if read, err := url.PathUnescape(part); err == nil {
			add(read)
		}
	}
	return out
}
