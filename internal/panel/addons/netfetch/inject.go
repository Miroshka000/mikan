package netfetch

import (
	"bytes"
	"cmp"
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
// values themselves included: what the answer is searched for.
func (d *draft) place(named []Secret, now time.Time) ([]string, error) {
	var out []string
	for _, i := range signedLast(named) {
		wire, err := d.placeOne(&named[i], now)
		if errors.Is(err, errUnfit) {
			return nil, misplaced(secretPointer(i))
		}
		if err != nil {
			return nil, err
		}
		out = append(out, wire...)
	}
	return out, nil
}

// signedLast is the order the secrets go into the request in: a signature covers all the others.
func signedLast(named []Secret) []int {
	var first, last []int
	for i := range named {
		if in := named[i].Inject; in != nil && in.SigV4 != nil {
			last = append(last, i)
		} else {
			first = append(first, i)
		}
	}
	return append(first, last...)
}

func (d *draft) placeOne(s *Secret, now time.Time) ([]string, error) {
	if s.Inject == nil || s.Value == "" || len(s.Value) > egress.SecretValueMaxBytes || s.Weak() {
		return nil, errUnfit
	}
	if err := d.inOnePiece(s); err != nil {
		return nil, err
	}
	wire, err := d.inject(s.Inject, s.Value, now)
	if err != nil || s.short() {
		return nil, err
	}
	if wire = append(wire, s.Value); slices.ContainsFunc(wire, repeats) {
		return nil, errUnfit // the text of the manifest around it may be what repeats
	}
	return wire, nil
}

// inOnePiece refuses a request for a range along with a secret the answer must not show: the addon
// would read the value a part at a time, and no part of it is looked for. No secret asks for a range
// either (setHeader), whichever comes first.
func (d *draft) inOnePiece(s *Secret) error {
	if !s.unseen() {
		return nil
	}
	for _, name := range egress.RangeHeaders {
		if written, ok := d.written[http.CanonicalHeaderKey(name)]; ok {
			return misplaced(headerPointer(written))
		}
	}
	return nil
}

// errUnfit: the secret itself does not fit: its value, what the settings gave its inject, or the
// place, which another secret has.
var errUnfit = errors.New("netfetch: the secret does not fit its place")

// inject puts one value where in says and gives the other texts it went out as.
func (d *draft) inject(in *manifest.Inject, value string, now time.Time) ([]string, error) {
	switch {
	case in.Header != "":
		return d.setFormatted(in.Header, in.Format, value)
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
	case in.URL: // draft.address has put it in its place
		return d.addressParts(value)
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

// setFormatted sets a header to the value inside of format and gives the parts of it a server may
// give back on their own.
func (d *draft) setFormatted(name, format, value string) ([]string, error) {
	header, ok := formatted(format, value)
	parts := egress.HeaderParts(header)
	if !ok || len(parts) > partsMax {
		return nil, errUnfit
	}
	return parts, d.setHeader(name, header)
}

// HeaderFits says whether a value inside of format has no more parts than setFormatted takes, so that the
// form tells it as the admin enters one.
func HeaderFits(format, value string) bool {
	header, ok := formatted(format, value)
	return ok && len(egress.HeaderParts(header)) <= partsMax
}

// formatted is the value inside of format, "" for the value alone; not ok without a place for it.
func formatted(format, value string) (header string, ok bool) {
	before, after, ok := strings.Cut(cmp.Or(format, slot), slot)
	return before + value + after, ok
}

// setHeader sets a header that is a secret's alone.
func (d *draft) setHeader(name, value string) error {
	key := http.CanonicalHeaderKey(name)
	if written, ok := d.written[key]; ok {
		return misplaced(headerPointer(written))
	}
	if key == headerAccept {
		value = withoutCharset(value)
	}
	lower := strings.ToLower(name)
	if value == "" || panelSets(name) || slices.Contains(egress.DroppedHeaders, lower) || slices.Contains(egress.RangeHeaders, lower) ||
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
	before, after, ok := strings.Cut(place, slot)
	if !ok {
		return nil, errUnfit
	}
	before, after = wireText(before), wireText(after)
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
	at, met := -1, false
	if open == json.Delim('{') && len(path) == 1 {
		at = int(dec.InputOffset())
	} else if open != json.Delim('{') && open != json.Delim('[') {
		return -1, nil // a text or a number: nothing in it to go into
	}
	for i := 0; dec.More(); i++ {
		key, err := memberKey(dec, open, i)
		if err != nil {
			return -1, err
		}
		switch {
		case key != path[0]:
			err = dec.Decode(new(json.RawMessage)) // not on the way
		case met || len(path) == 1:
			err = errMember
		default:
			met = true
			at, err = objectAt(dec, path[1:])
		}
		if err != nil {
			return -1, err
		}
	}
	_, err = dec.Token() // the closing one
	return at, err
}

// memberKey is what a pointer calls the i-th value inside of open: the key of an object's, which is
// read here, the index of an array's.
func memberKey(dec *json.Decoder, open json.Token, i int) (string, error) {
	if open == json.Delim('[') {
		return strconv.Itoa(i), nil
	}
	key, err := dec.Token()
	if err != nil {
		return "", err
	}
	name, _ := key.(string)
	return name, nil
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

// partsMax bounds the segments and the values of a secret address, the tails of its path and the
// parts of a header: each is searched for on its own, and a webhook has a few.
const partsMax = 32

// addressPart is a part of an address as it is written and as it reads.
type addressPart struct{ written, plain string }

func partOf(written string, read func(string) (string, error)) addressPart {
	plain, err := read(written)
	if err != nil {
		plain = written
	}
	return addressPart{written, plain}
}

// then is p with q behind it.
func (p addressPart) then(between string, q addressPart) addressPart {
	return addressPart{p.written + between + q.written, p.plain + between + q.plain}
}

// addressParts are the parts of a secret address a server may give back on their own: what goes
// out in the request line, after the host in its one form as well, the path and the query of it,
// the path from each of its segments on, the segments and the values of the query.
func (d *draft) addressParts(address string) ([]string, error) {
	u, err := wireURL(address)
	if err != nil {
		return nil, errUnfit
	}
	path, query := partOf(u.EscapedPath(), url.PathUnescape), partOf(u.RawQuery, url.QueryUnescape)
	target := path
	if u.RawQuery != "" {
		target = path.then("?", query)
	}
	whole := []addressPart{target, query, {strings.TrimRight(path.written, "/"), strings.TrimRight(path.plain, "/")}}
	if target.written != "" && target.written != "/" {
		whole = append(whole, addressPart{d.url.Host, d.url.Host}.then("", target))
	}
	var parts []addressPart
	for segment := range strings.SplitSeq(u.EscapedPath(), "/") {
		parts = append(parts, partOf(segment, url.PathUnescape))
	}
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		name, value, named := strings.Cut(pair, "=")
		if !named {
			value = name // ?token
		}
		parts = append(parts, partOf(value, url.QueryUnescape))
	}
	out, tails := longEnough(parts), pathTails(u.EscapedPath(), query)
	if len(out) > partsMax || len(tails) > partsMax {
		return nil, errUnfit
	}
	return slices.Concat(out, longEnough(whole), longEnough(tails)), nil
}

// pathTails are the path from each segment on, without the slashes around it: so a router writes
// the path it has no route for, and an application behind a prefix does not know the prefix. A
// query too short to be looked for on its own goes behind them as well.
func pathTails(path string, query addressPart) []addressPart {
	var out []addressPart
	for rest := strings.TrimLeft(path, "/"); rest != ""; {
		out = append(out, partOf(strings.TrimRight(rest, "/"), url.PathUnescape))
		if query.written != "" && utf8.RuneCountInString(query.plain) < egress.RedactPartMin {
			out = append(out, partOf(rest, url.PathUnescape).then("?", query))
		}
		_, rest, _ = strings.Cut(rest, "/")
		rest = strings.TrimLeft(rest, "/")
	}
	return out
}

// longEnough are the texts of parts to cut out (egress.RedactPartMin).
func longEnough(parts []addressPart) []string {
	var out []string
	for _, p := range parts {
		for _, text := range slices.Compact([]string{p.written, p.plain}) {
			if utf8.RuneCountInString(text) >= egress.RedactPartMin {
				out = append(out, text)
			}
		}
	}
	return out
}
