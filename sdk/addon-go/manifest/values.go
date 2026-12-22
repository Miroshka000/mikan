package manifest

import (
	"encoding/json"
	"maps"
	"math"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"unicode/utf8"
)

// The codes of a Problem. The list is closed: a form has a text for each.
const (
	ProblemRequired = "required"  // no value in a required field
	ProblemUnknown  = "unknown"   // the form has no such field
	ProblemType     = "type"      // a value of another type
	ProblemEnum     = "enum"      // none of the values the field lists
	ProblemTooSmall = "too_small" // below minimum
	ProblemTooBig   = "too_big"   // above maximum
	ProblemTooShort = "too_short" // fewer characters than minLength
	ProblemTooLong  = "too_long"  // more characters than maxLength
	ProblemTooFew   = "too_few"   // fewer items than minItems
	ProblemTooMany  = "too_many"  // more items than maxItems
	ProblemPattern  = "pattern"   // does not match pattern
	ProblemEmail    = "email"     // no e-mail address
	ProblemURL      = "url"       // no http or https address
	ProblemHost     = "host"      // no DNS name, an IP address included
	ProblemHTTPS    = "https"     // an address to open that is not https
	ProblemPort     = "port"      // an address to open on a port x-mikan-egress-ports lacks
	// ProblemTooMuch is of the form as a whole: its texts together are too long to match with its
	// patterns, and those past the budget were not matched.
	ProblemTooMuch = "too_much"
	// ProblemUnavailable is a value of a kind of object the panel cannot offer yet (x-mikan-ref).
	ProblemUnavailable = "unavailable"
)

// unavailableRefs are the kinds of x-mikan-ref without a picker yet: the panel has no segments
// as objects before phase 2, and the chats the admin grants come with step 7 of the plan (§3.3).
var unavailableRefs = []string{"segment", "chat"}

// Problem is a value the form does not take.
type Problem struct {
	// Field is the field of the form itself, as in the problems an addon answers configure with;
	// "" is the form as a whole.
	Field string
	// Pointer is the JSON pointer of the value among the values, such as /menu_hosts/2.
	Pointer string
	Code    string
}

// OpenedHost is a host the admin entered in a field that opens it (§3.3).
type OpenedHost struct {
	Field string // of the form itself
	Host  string // as NormalizeHost gives it
	// Egress opens Host to the addon on Ports; Links lets the bot's messages link to it.
	Egress bool
	Ports  []int
	Links  bool
}

// ObjectRef is the id of an object of the panel the admin picked (x-mikan-ref).
type ObjectRef struct {
	Field   string // of the form itself
	Pointer string // of the value among the values
	Kind    string // tariff, group, folder, node, inbound
	ID      any    // the value as it came
}

// Checked is what a form makes of values.
type Checked struct {
	// Problems are none for values the form takes, and at most as many as an answer to configure
	// may have.
	Problems []Problem
	// Hosts are those the values open. Values with a problem are not the form's: of them these are
	// only the hosts without one of their own.
	Hosts []OpenedHost
	// Refs are the objects of the panel the values name.
	Refs []ObjectRef
}

// Check goes over the values of a form once. The values are as encoding/json reads an object, its
// numbers float64 or json.Number. A nil s is of an addon without a form, which has no field for any
// value.
//
// It knows nothing of the panel: whether the object of an ObjectRef is there, and whether an
// OpenedHost may be opened, is the caller's to check.
func (s *Settings) Check(values map[string]any) Checked {
	c := newFormCheck(valuesMatchBudget)
	if s == nil {
		s = new(Settings)
	}
	c.object("", s.Properties, s.Required, values)
	return Checked{Problems: c.problems, Hosts: c.hosts, Refs: c.refs}
}

// ValidateValues are the Problems of Check. This and the two below match the whole form each time:
// who needs more than one of them calls Check.
func (s *Settings) ValidateValues(values map[string]any) []Problem { return s.Check(values).Problems }

// OpenedHosts are the Hosts of Check.
func (s *Settings) OpenedHosts(values map[string]any) []OpenedHost { return s.Check(values).Hosts }

// ObjectRefs are the Refs of Check.
func (s *Settings) ObjectRefs(values map[string]any) []ObjectRef { return s.Check(values).Refs }

// Fitting are the values the form takes, field by field: of values saved under the form of another
// version, those of a field that is gone, of another type or out of its new bounds are left out, and
// what is wrong with one leaves no other out. A field without a value is none's problem here.
func (s *Settings) Fitting(values map[string]any) map[string]any {
	kept := map[string]any{}
	if s == nil {
		return kept
	}
	c := newFormCheck(valuesMatchBudget) // one for all: the budget is of the form as a whole
	for _, name := range slices.Sorted(maps.Keys(values)) {
		field := s.Properties[name]
		if field == nil {
			continue
		}
		c.problems = nil
		if c.value("", field, values[name], marks{}); len(c.problems) == 0 {
			kept[name] = values[name]
		}
	}
	return kept
}

// formCheck goes over the values of a form once and collects what its callers ask of them.
type formCheck struct {
	field string // the field of the form the values at hand lie in
	// defaults: the values are the manifest's own, so what the panel cannot offer yet is no fault.
	defaults bool
	patterns matcher
	enums    map[*Field]map[string]bool // the enum of each field met, by valueKey
	problems []Problem
	hosts    []OpenedHost
	refs     []ObjectRef
}

// newFormCheck checks values whose matching with the patterns visits at most so many
// instructions.
func newFormCheck(visits int) *formCheck {
	return &formCheck{patterns: newMatcher(visits)}
}

func (c *formCheck) problem(at, code string) {
	p := Problem{Field: c.field, Pointer: at, Code: code}
	if code == ProblemTooMuch {
		p = Problem{Code: code}
		if slices.Contains(c.problems, p) {
			return // the form has it once
		}
	}
	if len(c.problems) < problemsMax {
		c.problems = append(c.problems, p)
	}
}

// object checks the values of the object at the pointer at, "" being the form itself.
func (c *formCheck) object(at string, fields map[string]*Field, required []string, values map[string]any) {
	isForm := at == ""
	for _, name := range slices.Sorted(slices.Values(required)) {
		if _, ok := values[name]; ok {
			continue
		}
		if isForm {
			c.field = name
		}
		c.problem(join(at, name), missingCode(fields[name]))
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		field := fields[name]
		if isForm {
			c.field = name
		}
		if field == nil {
			if isForm {
				c.field = ""
			}
			c.problem(join(at, name), ProblemUnknown)
			continue
		}
		c.value(join(at, name), field, values[name], marks{})
	}
}

// missingCode is the problem of a required field without a value: one the admin cannot pick
// yet says so.
func missingCode(f *Field) string {
	if f != nil && slices.Contains(unavailableRefs, f.Ref) {
		return ProblemUnavailable
	}
	return ProblemRequired
}

// marks are the extensions that hold for a value: its field's and those of the arrays it is in.
type marks struct {
	ref           string
	egress, links bool
	ports         []int
}

func (m marks) with(f *Field) marks {
	if f.Ref != "" {
		m.ref = f.Ref
	}
	if f.Egress {
		m.egress = true
		ports := f.EgressPorts
		if ports == nil {
			ports = defaultPorts
		}
		m.ports = slices.Concat(m.ports, ports)
	}
	m.links = m.links || f.Links
	return m
}

// value checks the value at the pointer at by its field; around are the marks of the arrays
// the value is in.
func (c *formCheck) value(at string, f *Field, v any, around marks) {
	m := around.with(f)
	switch {
	case !c.defaults && slices.Contains(unavailableRefs, f.Ref):
		c.problem(at, ProblemUnavailable)
		return
	case f.Type != "" && !fitsType(v, f.Type):
		c.problem(at, ProblemType)
		return
	case len(f.Enum) > 0 && !c.lists(f, v):
		c.problem(at, ProblemEnum)
		return
	}
	switch v := v.(type) {
	case []any:
		c.list(at, f, v, m)
		return
	case map[string]any:
		c.object(at, f.Properties, f.Required, v)
		return
	case string:
		c.text(at, f, v, m)
	default:
		c.number(at, f, v)
	}
	if m.ref != "" {
		c.refs = append(c.refs, ObjectRef{Field: c.field, Pointer: at, Kind: m.ref, ID: v})
	}
}

// lists says whether v is one of the enum of the field.
func (c *formCheck) lists(f *Field, v any) bool {
	values, met := c.enums[f]
	if !met {
		values = make(map[string]bool, len(f.Enum))
		for _, e := range f.Enum {
			values[valueKey(e)] = true
		}
		if c.enums == nil {
			c.enums = map[*Field]map[string]bool{}
		}
		c.enums[f] = values
	}
	return values[valueKey(v)]
}

func (c *formCheck) list(at string, f *Field, list []any, m marks) {
	n := int64(len(list))
	switch {
	case f.MinItems != nil && n < *f.MinItems:
		c.problem(at, ProblemTooFew)
	case f.MaxItems != nil && n > *f.MaxItems:
		c.problem(at, ProblemTooMany)
	}
	if f.Items == nil {
		return // the manifest was refused for it
	}
	for i, item := range list {
		c.value(joinIndex(at, i), f.Items, item, m)
	}
}

func (c *formCheck) number(at string, f *Field, v any) {
	x, ok := numberOf(v)
	switch {
	case !ok:
	case f.Minimum != nil && x < *f.Minimum:
		c.problem(at, ProblemTooSmall)
	case f.Maximum != nil && x > *f.Maximum:
		c.problem(at, ProblemTooBig)
	}
}

func (c *formCheck) text(at string, f *Field, s string, m marks) {
	n := int64(utf8.RuneCountInString(s))
	switch {
	case f.MinLength != nil && n < *f.MinLength:
		c.problem(at, ProblemTooShort)
		return
	case f.MaxLength != nil && n > *f.MaxLength:
		c.problem(at, ProblemTooLong)
		return
	}
	if f.Pattern != "" {
		if code := c.patterns.check(f.Pattern, s); code != "" {
			c.problem(at, code)
			return
		}
	}
	host, code := readFormat(f.Format, s, m)
	if code != "" {
		c.problem(at, code)
		return
	}
	if host != "" && (m.egress || m.links) {
		c.hosts = append(c.hosts, OpenedHost{Field: c.field, Host: host, Egress: m.egress, Ports: m.ports, Links: m.links})
	}
}

// readFormat checks a text by the format of its field and gives the host in it, or the code of
// its problem.
func readFormat(format, s string, m marks) (host, code string) {
	switch format {
	case FormatEmail:
		if !isEmail(s) {
			return "", ProblemEmail
		}
		return "", ""
	case FormatHost:
		return readHost(s)
	case FormatURL:
		return readURL(s, m)
	}
	return "", ""
}

// maxEmail is the longest address mail goes to (RFC 5321, 4.5.3.1.3).
const maxEmail = 254

// isEmail says whether s is one address alone, without a name beside it.
func isEmail(s string) bool {
	if len(s) > maxEmail {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s
}

func readHost(s string) (host, code string) {
	host, err := NormalizeHost(s)
	if err != nil {
		return "", ProblemHost
	}
	return host, ""
}

// readURL checks an address. One whose host is opened is https to a DNS name, and with egress
// on a port that is opened too.
func readURL(s string, m marks) (host, code string) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return "", ProblemURL
	}
	if !m.egress && !m.links {
		return "", ""
	}
	if u.Scheme != "https" {
		return "", ProblemHTTPS
	}
	if m.egress && !slices.Contains(m.ports, portOf(u)) {
		return "", ProblemPort
	}
	return readHost(u.Hostname())
}

// httpsPort is where an https address without a port leads.
const httpsPort = 443

// portOf is the port of an https address, 0 for one no port has.
func portOf(u *url.URL) int {
	if u.Port() == "" {
		return httpsPort
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		return 0
	}
	return int(port)
}

// fitsType says whether v, a value of JSON, is of a type of the form. 7.0 is an integer here:
// a value is the admin's, not of a signed file, and JavaScript has one kind of number.
func fitsType(v any, t string) bool {
	switch v.(type) {
	case string:
		return t == typeString
	case bool:
		return t == typeBoolean
	case []any:
		return t == typeArray
	case map[string]any:
		return t == typeObject
	}
	x, ok := numberOf(v)
	return ok && (t == typeNumber || t == typeInteger && x == math.Trunc(x))
}

// numberOf reads a number of JSON that a float64 holds.
func numberOf(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, !math.IsInf(v, 0) && !math.IsNaN(v)
	case json.Number:
		x, err := floatOf(v)
		return x, err == nil
	}
	return 0, false
}
