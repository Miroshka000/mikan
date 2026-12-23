package manifest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// readValues reads the values of a form as encoding/json does by default, and as it does with
// UseNumber.
func readValues(t *testing.T, text string) (floats, numbers map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &floats); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&numbers); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return floats, numbers
}

// checkProblems wants the form to find just the problems, written "pointer code".
func checkProblems(t *testing.T, s *Settings, values string, want ...string) {
	t.Helper()
	floats, numbers := readValues(t, values)
	for _, read := range []map[string]any{floats, numbers} {
		var got []string
		for _, p := range s.ValidateValues(read) {
			got = append(got, p.Pointer+" "+p.Code)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", values, got, want)
		}
	}
}

func TestValidateValuesOfTheFullForm(t *testing.T) {
	s := mustParse(t, readFixture(t, "valid/full.json")).Settings
	checkProblems(t, s, `{"bonus_days": 7, "welcome": "Hi"}`)
	checkProblems(t, s, `{"bonus_days": 30, "share": 0.5, "welcome": "Hi", "contact": "a@acme.dev", "notify": true, "mode": 4.5,
		"gift_tariff": 3, "crm_host": "crm.acme.dev", "status_url": "https://status.acme.dev/x?y=1", "menu_hosts": ["acme.dev", "HELP.acme.dev."],
		"quiet": {"from": "22:00"}, "account_sid": "AC1", "region": "eu-west-1", "key_id": ""}`)
	checkProblems(t, s, `{}`, "/bonus_days required", "/welcome required")
}

// Every code of the closed list, by the least that brings it.
func TestProblemCodes(t *testing.T) {
	for _, tc := range []struct {
		field, value, want string
	}{
		{`"type": "string"`, `5`, "type"},
		{`"type": "string"`, `null`, "type"},
		{`"type": "integer"`, `"5"`, "type"},
		{`"type": "integer"`, `5.5`, "type"},
		{`"type": "integer"`, `7.0`, ""},
		{`"type": "integer"`, `-3`, ""},
		{`"type": "integer"`, `true`, "type"},
		{`"type": "number"`, `5.5`, ""},
		{`"type": "number"`, `"5.5"`, "type"},
		{`"type": "boolean"`, `0`, "type"},
		{`"type": "array", "items": {"type": "string"}`, `{}`, "type"},
		{`"type": "object", "properties": {}`, `[]`, "type"},
		{`"enum": ["a", 1]`, `"b"`, "enum"},
		{`"enum": ["a", 1]`, `"1"`, "enum"},
		{`"enum": ["a", 1]`, `1.0`, ""},
		{`"enum": ["a", 1]`, `["a"]`, "enum"},
		{`"type": "integer", "minimum": 1`, `0`, "too_small"},
		{`"type": "integer", "minimum": 1`, `1`, ""},
		{`"type": "number", "maximum": 0.5`, `0.51`, "too_big"},
		{`"type": "number", "maximum": 0.5`, `0.5`, ""},
		{`"type": "string", "minLength": 2`, `"я"`, "too_short"},
		{`"type": "string", "minLength": 2`, `"яя"`, ""},
		{`"type": "string", "maxLength": 2`, `"яяя"`, "too_long"},
		{`"type": "string", "maxLength": 2`, `"яя"`, ""},
		{`"type": "array", "items": {"type": "integer"}, "minItems": 1`, `[]`, "too_few"},
		{`"type": "array", "items": {"type": "integer"}, "maxItems": 1`, `[1, 2]`, "too_many"},
		{`"type": "string", "pattern": "b+"`, `"abba"`, ""}, // anywhere in the text, as JSON Schema has it
		{`"type": "string", "pattern": "^b+$"`, `"abba"`, "pattern"},
		{`"type": "string", "pattern": "^b+$"`, `"b\n"`, "pattern"},
		{`"type": "string", "format": "email"`, `"admin@acme.dev"`, ""},
		{`"type": "string", "format": "email"`, `"Admin <admin@acme.dev>"`, "email"},
		{`"type": "string", "format": "email"`, `"admin"`, "email"},
		{`"type": "string", "format": "email"`, `"a@acme.dev, b@acme.dev"`, "email"},
		{`"type": "string", "format": "email"`, `"a@acme.dev\r\nBcc: b@acme.dev"`, "email"},
		{`"type": "string", "format": "host"`, `"API.acme.dev."`, ""},
		{`"type": "string", "format": "host"`, `"acme.dev:443"`, "host"},
		{`"type": "string", "format": "host"`, `"10.0.0.1"`, "host"},
		{`"type": "string", "format": "url"`, `"http://10.0.0.1:8080/x"`, ""},
		{`"type": "string", "format": "url"`, `"https://acme.dev"`, ""},
		{`"type": "string", "format": "url"`, `""`, "url"},
		{`"type": "string", "format": "url"`, `"acme.dev/x"`, "url"},
		{`"type": "string", "format": "url"`, `"//acme.dev/x"`, "url"},
		{`"type": "string", "format": "url"`, `"https:acme.dev"`, "url"},
		{`"type": "string", "format": "url"`, `"https://"`, "url"},
		{`"type": "string", "format": "url"`, `"https://:443/"`, "url"},
		{`"type": "string", "format": "url"`, `"javascript:alert(1)"`, "url"},
		{`"type": "string", "format": "url"`, `"tg://resolve?domain=x"`, "url"},
		{`"type": "integer", "x-mikan-ref": "segment"`, `5`, "unavailable"},
		{`"type": "integer", "x-mikan-ref": "chat"`, `"x"`, "type"},
		{`"type": "integer", "x-mikan-ref": "tariff"`, `5`, ""},
		{`"type": "array", "items": {"type": "integer"}, "x-mikan-ref": "chat"`, `[-100123]`, ""},
	} {
		s := form(t, oneField(tc.field))
		if tc.want == "" {
			checkProblems(t, s, `{"x": `+tc.value+`}`)
			continue
		}
		checkProblems(t, s, `{"x": `+tc.value+`}`, "/x "+tc.want)
	}
	checkProblems(t, form(t, oneField(`"type": "string"`)), `{"y": 1}`, "/y unknown")
	checkProblems(t, nil, `{"y": 1}`, "/y unknown") // an addon without a form
	checkProblems(t, nil, `{}`)
}

// The address of a field that opens its host: https to a DNS name, with egress on a port of
// x-mikan-egress-ports, 443 when the manifest names none.
func TestValuesOfHostsToOpen(t *testing.T) {
	const egressURL = `"type": "string", "format": "url", "x-mikan-egress": true`
	for _, tc := range []struct {
		field, value, want string
	}{
		{egressURL, "https://crm.acme.dev/hook", ""},
		{egressURL, "https://CRM.acme.dev.:443/", ""},
		{egressURL, "https://crm.acme.dev:0443/", ""},
		{egressURL, "https://crm.acme.dev:/", ""},
		{egressURL, "HTTPS://crm.acme.dev/", ""},
		{egressURL, "https://user:pass@crm.acme.dev/", ""},
		{egressURL, "http://crm.acme.dev/", ProblemHTTPS},
		{egressURL, "http://crm.acme.dev:443/", ProblemHTTPS},
		{egressURL, "https://crm.acme.dev:8443/", ProblemPort},
		{egressURL, "https://crm.acme.dev:0/", ProblemPort},
		{egressURL, "https://crm.acme.dev:65979/", ProblemPort}, // 443 in 16 bits
		{egressURL, "https://127.0.0.1/", ProblemHost},
		{egressURL, "https://[::1]/", ProblemHost},
		{egressURL, "https://localhost/", ProblemHost},
		{egressURL, "https://2130706433/", ProblemHost},
		{egressURL, "https://пример.рф/", ProblemHost},
		{egressURL, "https://crm.acme.dev\\@evil.dev/", ProblemURL},
		{egressURL, "https://crm.acme.dev%2eevil.dev/", ProblemURL},
		{egressURL, "https://crm.acme.dev/\n", ProblemURL},
		{egressURL + `, "x-mikan-egress-ports": [465, 8443]`, "https://crm.acme.dev:8443/", ""},
		{egressURL + `, "x-mikan-egress-ports": [465, 8443]`, "https://crm.acme.dev/", ProblemPort},
		{`"type": "string", "format": "url", "x-mikan-links": true`, "https://acme.dev:8443/", ""},
		{`"type": "string", "format": "url", "x-mikan-links": true`, "http://acme.dev/", ProblemHTTPS},
		{`"type": "string", "format": "url", "x-mikan-links": true`, "https://10.0.0.1/", ProblemHost},
		{`"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [465]`, "smtp.acme.dev", ""},
	} {
		want := []string(nil)
		if tc.want != "" {
			want = []string{"/x " + tc.want}
		}
		checkProblems(t, form(t, oneField(tc.field)), string(encode(t, map[string]string{"x": tc.value})), want...)
	}
}

// A problem names the field of the form it is shown at and the place inside it.
func TestProblemPlaces(t *testing.T) {
	s := form(t, `{"type": "object", "properties": {
		"a": {"title": {"en": "A"}, "type": "array", "items": {"type": "object", "properties": {"b": {"title": {"en": "B"}, "type": "integer"}}, "required": ["b"]}},
		"seg": {"title": {"en": "S"}, "type": "integer", "x-mikan-ref": "segment"}}, "required": ["seg"]}`)
	floats, _ := readValues(t, `{"a": [{"b": 1}, {"b": "x", "c/d": 1}, {}], "zz": 1}`)
	want := []Problem{
		{Field: "seg", Pointer: "/seg", Code: ProblemUnavailable},
		{Field: "a", Pointer: "/a/1/b", Code: ProblemType},
		{Field: "a", Pointer: "/a/1/c~1d", Code: ProblemUnknown},
		{Field: "a", Pointer: "/a/2/b", Code: ProblemRequired},
		{Field: "", Pointer: "/zz", Code: ProblemUnknown},
	}
	if got := s.ValidateValues(floats); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

func TestProblemsAreBounded(t *testing.T) {
	s := form(t, oneField(`"type": "array", "items": {"type": "integer"}`))
	values, _ := readValues(t, `{"x": [`+strings.Repeat(`"a", `, 5000)+`"a"]}`)
	if got := s.ValidateValues(values); len(got) != problemsMax {
		t.Errorf("%d problems, want %d", len(got), problemsMax)
	}
}

// What the values open is read once, by the same reading that checks them: the host of an
// array's items, of an object in the form, and none of a value with a problem.
func TestOpenedHosts(t *testing.T) {
	s := form(t, `{"type": "object", "properties": {
		"crm": {"title": {"en": "C"}, "type": "string", "format": "url", "x-mikan-egress": true, "x-mikan-links": true},
		"menu": {"title": {"en": "M"}, "type": "array", "items": {"type": "string", "format": "host"}, "x-mikan-links": true},
		"mail": {"title": {"en": "S"}, "type": "object", "properties": {
			"smtp": {"title": {"en": "S"}, "type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [465]}}},
		"both": {"title": {"en": "B"}, "type": "array", "x-mikan-egress": true, "x-mikan-egress-ports": [8443],
			"items": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-links": true}},
		"plain": {"title": {"en": "P"}, "type": "string", "format": "url"},
		"unmarked": {"title": {"en": "U"}, "type": "string", "format": "host"}}}`)
	floats, _ := readValues(t, `{"crm": "https://user@CRM.Acme.dev./x", "menu": ["acme.dev", "10.0.0.1", "Help.acme.dev"],
		"mail": {"smtp": "smtp.acme.dev"}, "both": ["b.acme.dev"], "plain": "https://plain.acme.dev/", "unmarked": "unmarked.acme.dev"}`)
	want := []OpenedHost{
		{Field: "both", Host: "b.acme.dev", Egress: true, Ports: []int{8443, 443}, Links: true},
		{Field: "crm", Host: "crm.acme.dev", Egress: true, Ports: []int{443}, Links: true},
		{Field: "mail", Host: "smtp.acme.dev", Egress: true, Ports: []int{465}},
		{Field: "menu", Host: "acme.dev", Links: true},
		{Field: "menu", Host: "help.acme.dev", Links: true},
	}
	if got := s.OpenedHosts(floats); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// What is left of values under a form: each field by itself, whatever is wrong with the others or
// missing, and never past what matching the patterns of a form may take.
func TestFitting(t *testing.T) {
	s := form(t, `{"type": "object", "properties": {"days": {"type": "integer", "maximum": 14, "title": {"en": "D"}}, "mode": {"enum": ["a", "b"], "title": {"en": "M"}},
		"hosts": {"type": "array", "items": {"type": "string", "format": "host"}, "title": {"en": "H"}},
		"box": {"type": "object", "properties": {"in": {"type": "string", "title": {"en": "I"}}}, "required": ["in"], "title": {"en": "B"}},
		"segment": {"type": "string", "x-mikan-ref": "segment", "title": {"en": "S"}}, "must": {"type": "string", "title": {"en": "R"}}}, "required": ["must"]}`)
	floats, numbers := readValues(t, `{"days": 21, "mode": "a", "hosts": ["acme.dev", "x"], "box": {"in": "y"}, "segment": "7", "gone": 1}`)
	for _, read := range []map[string]any{floats, numbers} {
		if got, want := s.Fitting(read), map[string]any{"mode": "a", "box": map[string]any{"in": "y"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("kept %v, want %v", got, want)
		}
	}
	many := make([]any, 200)
	for i := range many {
		many[i] = "x"
	}
	if got := s.Fitting(map[string]any{"hosts": many, "mode": "b"}); !reflect.DeepEqual(got, map[string]any{"mode": "b"}) {
		t.Errorf("after a field of 200 problems: %v", got)
	}
	var none *Settings
	if got := none.Fitting(floats); got == nil || len(got) != 0 {
		t.Errorf("no form keeps %v", got)
	}

	const wide = `"type": "string", "pattern": "^(?:[a-z]{1,50}|[0-9]{1,50}|x[A-Z]{2,50})+$", "title": {"en": "W"}`
	heavy := form(t, `{"type": "object", "properties": {"a": {`+wide+`}, "b": {`+wide+`}, "plain": {"type": "string", "title": {"en": "P"}}}}`)
	long := strings.Repeat("abc", 40_000)
	if got := heavy.Fitting(map[string]any{"a": long, "b": "abc", "plain": "p"}); !reflect.DeepEqual(got, map[string]any{"plain": "p"}) {
		t.Errorf("past the budget of the patterns: %d fields kept", len(got))
	}
}

func TestObjectRefs(t *testing.T) {
	s := form(t, `{"type": "object", "properties": {
		"gift": {"title": {"en": "G"}, "type": "integer", "x-mikan-ref": "tariff"},
		"nodes": {"title": {"en": "N"}, "type": "array", "items": {"type": "integer"}, "x-mikan-ref": "node"},
		"folders": {"title": {"en": "F"}, "type": "array", "items": {"type": "integer", "x-mikan-ref": "folder"}},
		"chat": {"title": {"en": "C"}, "type": "integer", "x-mikan-ref": "chat"},
		"plain": {"title": {"en": "P"}, "type": "integer"}}}`)
	_, numbers := readValues(t, `{"gift": 3, "nodes": [1, "x", 2], "folders": [9], "chat": -100, "plain": 5}`)
	want := []ObjectRef{
		{Field: "chat", Pointer: "/chat", Kind: "chat", ID: number(-100)},
		{Field: "folders", Pointer: "/folders/0", Kind: "folder", ID: number(9)},
		{Field: "gift", Pointer: "/gift", Kind: "tariff", ID: number(3)},
		{Field: "nodes", Pointer: "/nodes/0", Kind: "node", ID: number(1)},
		{Field: "nodes", Pointer: "/nodes/2", Kind: "node", ID: number(2)},
	}
	if got := s.ObjectRefs(numbers); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// A value of the admin is held to its bounds by what it is, however long its exponent.
func TestLongNumberAgainstItsBounds(t *testing.T) {
	s := form(t, oneField(`"type": "number", "minimum": 1`))
	problems := s.ValidateValues(map[string]any{"x": longZero})
	if len(problems) != 1 || problems[0].Code != ProblemTooSmall {
		t.Errorf("%v, want %s", problems, ProblemTooSmall)
	}
}

// Values that JSON Schema has for equal have one key, and no two others share one.
func TestValueKey(t *testing.T) {
	for _, same := range [][]any{
		{json.Number("7"), json.Number("7.0"), json.Number("70e-1"), 7.0},
		{json.Number("0"), json.Number("-0"), json.Number("0.0"), longZero, 0.0},
		{json.Number("0.1"), json.Number("0.10"), 0.1},
		{json.Number("1e21"), 1e21},
	} {
		for _, v := range same[1:] {
			if valueKey(v) != valueKey(same[0]) {
				t.Errorf("%v (%T) and %v differ: %s, %s", v, v, same[0], valueKey(v), valueKey(same[0]))
			}
		}
	}
	different := []any{"7", json.Number("7"), true, nil, []any{json.Number("7")}, map[string]any{"a": nil}, "true", "null",
		json.Number("9007199254740992"), json.Number("9007199254740993"), json.Number("1e400"), json.Number("2e400")}
	for i, a := range different {
		for _, b := range different[i+1:] {
			if valueKey(a) == valueKey(b) {
				t.Errorf("%s and %s share a key", fmt.Sprintf("%T(%v)", a, a), fmt.Sprintf("%T(%v)", b, b))
			}
		}
	}
}
