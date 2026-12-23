package manifest

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// maxCost is what a small manifest and the values of its form may make the panel allocate, MiB.
const maxCost = 24

// slowest is what refusing one may take on a loaded machine, under the race detector too.
const slowest = 5 * time.Second

// texts are the properties of an object of n string fields, each with the pattern.
func texts(n int, pattern string) string {
	fields := make([]string, n)
	for i := range fields {
		fields[i] = `"f` + number(i).String() + `": {"type": "string", "title": {"en": "F"}, "pattern": "` + pattern + `"}`
	}
	return `"properties": {` + strings.Join(fields, ", ") + `}`
}

// valuesOf gives each field of texts the text.
func valuesOf(n int, text string) string {
	values := make([]string, n)
	for i := range values {
		values[i] = `"f` + number(i).String() + `": "` + text + `"`
	}
	return `{` + strings.Join(values, ", ") + `}`
}

// listOf is a JSON array of n times the item.
func listOf(n int, item string) string {
	return "[" + strings.TrimSuffix(strings.Repeat(item+", ", n), ", ") + "]"
}

// localWith is the manifest of a local addon with the settings.
func localWith(t testing.TB, settings string) []byte {
	t.Helper()
	doc := decodeTree(t, readFixture(t, "valid/local-external.json")).(map[string]any)
	doc["settings"] = decodeTree(t, []byte(settings))
	return encode(t, doc)
}

// allocated is what f allocates, in MiB.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) >> 20
}

// The patterns of a form are bounded together, wherever its fields lie, and before a default is
// matched with any of them. Each of these patterns is within the budget alone.
func TestPatternBudgetIsOfTheWholeForm(t *testing.T) {
	const pattern = "^(?:abcdefghijklmnopqr){1000}$" // 19 000 of the 20 000 instructions
	form(t, `{"type": "object", `+texts(1, pattern)+`}`)
	for name, tc := range map[string]struct{ settings, pointer string }{
		"fields of the form": {`{"type": "object", ` + texts(2, pattern) + `}`, "/settings/properties/f1/pattern"},
		"fields of an object with a default": {
			oneField(`"type": "object", ` + texts(60, pattern) + `, "default": ` + valuesOf(60, "a")),
			"/settings/properties/x/properties/f1/pattern"},
		"fields of items with a default": {
			oneField(`"type": "array", "items": {"type": "object", ` + texts(60, pattern) + `}, "default": [` + valuesOf(60, "a") + `]`),
			"/settings/properties/x/items/properties/f1/pattern"},
	} {
		body := localWith(t, tc.settings)
		var e *Error
		if used := allocated(func() { e = refusal(t, body) }); used > maxCost {
			t.Errorf("%s: refused for %d MiB", name, used)
		}
		if e.Pointer != tc.pointer || !strings.Contains(e.Reason, "too large") {
			t.Errorf("%s: %+v, want %s too large", name, e, tc.pointer)
		}
	}
}

// A form Parse takes costs little to use as well: a class of Unicode, here of 1562 ranges, is
// kept once and not in every instruction of its repetitions.
func TestWideClassesAreKeptOnce(t *testing.T) {
	const n = 20
	settings := `{"type": "object", ` + texts(n, `^[\\p{Lu}\\p{Mn}\\p{Nd}\\p{So}\\p{Po}\\p{Lo}]{0,450}$`) + `}`
	for i := range n { // a pattern is compiled once, so each is one of its own
		settings = strings.Replace(settings, ",450}", ","+number(470+i).String()+"}", 1)
	}
	s := form(t, settings)
	values, _ := readValues(t, valuesOf(n, "A"))
	used := allocated(func() {
		if problems := s.ValidateValues(values); len(problems) > 0 {
			t.Errorf("%v", problems)
		}
	})
	if used > maxCost {
		t.Errorf("the values are checked for %d MiB", used)
	}
}

// Each thread of regexp keeps the place of every group of its pattern, so what matching allocates is
// the program times the groups: a pattern has a few of them, and all of those cost little.
func TestGroupsOfAPatternAreBounded(t *testing.T) {
	withGroups := func(n int) string {
		return oneField(`"type": "string", "pattern": "^` + strings.Repeat("()", n) + `(?:.?.?.?.?.?.?){1000}$", "default": "` + strings.Repeat("a", 240) + `"`)
	}
	body := localWith(t, withGroups(maxGroups))
	if used := allocated(func() {
		if _, err := Parse(body); err != nil {
			t.Error(err)
		}
	}); used > maxCost {
		t.Errorf("%d groups: read for %d MiB", maxGroups, used)
	}
	if e := refusal(t, localWith(t, withGroups(maxGroups+1))); e.Pointer != "/settings/properties/x/pattern" || !strings.Contains(e.Reason, "groups") {
		t.Errorf("%d groups: %+v", maxGroups+1, e)
	}
}

// Reading a pattern may take longer than its program tells: a class of Unicode is thousands of
// characters in a few, and (?i) goes over each character of a range.
func TestReadingOfPatternsIsBounded(t *testing.T) {
	for name, pattern := range map[string]string{
		"classes of Unicode":         "[" + strings.Repeat(`\\pL`, 160) + "]",
		"negated classes of Unicode": "[" + strings.Repeat(`\\P{L}`, 100) + "]",
		"ranges under (?i)":          "(?i)[" + strings.Repeat("C-\U0001e942", 160) + "]",
		"escaped ranges under (?i":   "(?s-m:(?mi-s:[" + strings.Repeat(`C-\\x{1e942}`, 40) + "]))",
	} {
		body := localWith(t, `{"type": "object", `+texts(50, pattern)+`}`)
		started := time.Now()
		if e := refusal(t, body); !strings.HasSuffix(e.Pointer, "/pattern") || !strings.Contains(e.Reason, "too large") {
			t.Errorf("%s: %+v", name, e)
		}
		if took := time.Since(started); took > slowest {
			t.Errorf("%s: refused in %v", name, took)
		}
	}
	// What forms ask for passes, in all 64 fields.
	form(t, `{"type": "object", `+texts(64, `(?i)^[\\p{L}\\p{N}а-яё0-9 _-]{1,64}$`)+`}`)
	form(t, oneField(`"type": "string", "pattern": "^\\p{L}{1,1000}$"`))
}

// required is looked at before the defaults: they cost the more, the more names they lack.
func TestRequiredIsCheckedBeforeTheDefaults(t *testing.T) {
	missing := make([]string, 4000)
	for i := range missing {
		missing[i] = `"m` + number(i).String() + `"`
	}
	body := localWith(t, oneField(`"type": "array", "items": {"type": "object", "properties": {}, "required": [`+
		strings.Join(missing, ", ")+`]}, "default": `+listOf(8000, "{}")))
	started := time.Now()
	if e := refusal(t, body); e.Pointer != "/settings/properties/x/items/required/0" {
		t.Errorf("%+v", e)
	}
	if took := time.Since(started); took > slowest {
		t.Errorf("refused in %v", took)
	}
}

// Defaults too long for the patterns of the form are refused as that, not for one that fits.
func TestDefaultsTooLongForThePatterns(t *testing.T) {
	const field = `"type": "string", "pattern": "^[^<>]{1,1000}$"`
	long := `"` + strings.Repeat("я", 1000) + `"`
	form(t, oneField(`"type": "array", "items": {`+field+`}, "default": `+listOf(2, long)))
	body := localWith(t, oneField(`"type": "array", "items": {`+field+`}, "default": `+listOf(5, long)))
	if e := refusal(t, body); e.Pointer != "/settings/properties/x/default" || !strings.Contains(e.Reason, "too long for the patterns") {
		t.Errorf("%+v", e)
	}
}

// Values such as admins enter are matched in full, however large the pattern counts. Past the
// budget the form as a whole has the problem, no field whose value fits.
func TestLongValuesAgainstPatterns(t *testing.T) {
	s := form(t, `{"type": "object", `+texts(2, "^[^<>]{1,1000}$")+`}`)
	checkProblems(t, s, valuesOf(2, strings.Repeat("я", 900)))
	checkProblems(t, s, valuesOf(2, "<"), "/f0 pattern", "/f1 pattern")

	hosts := form(t, oneField(`"type": "array", "items": {"type": "string", "pattern": "^[a-z0-9.-]{1,253}$"}`))
	const host = `"mail-relay-01.eu-west.example.com"`
	checkProblems(t, hosts, `{"x": `+listOf(400, host)+`}`)
	checkProblems(t, hosts, `{"x": `+listOf(20000, host)+`}`, " too_much")

	// The callers match a form several times over, so one text a form asks for stays far from what
	// takes seconds.
	heavy := form(t, oneField(`"type": "string", "minLength": 1000, "pattern": "^(?:.?.?.?.?.?.?){1000}$"`))
	checkProblems(t, heavy, `{"x": "`+strings.Repeat("a", 1000)+`"}`)
	checkProblems(t, heavy, `{"x": "`+strings.Repeat("a", 4800)+`"}`, " too_much")
}

// A matcher nobody gave a budget has none: it says so instead of matching.
func TestMatcherWithoutABudget(t *testing.T) {
	if code := new(matcher).check("^a$", "a"); code != ProblemTooMuch {
		t.Errorf("%q, want %s", code, ProblemTooMuch)
	}
}
