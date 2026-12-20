package addonspec

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// contributions are the paths of contributes in points.yaml with the point or part of each.
func contributions(t *testing.T, c *Contract) map[string]Contribution {
	t.Helper()
	out, err := c.Points.Contributions()
	if err != nil {
		t.Fatalf("points.yaml: %v", err)
	}
	return out
}

// schemaContributes are the keys of contributes in manifest.schema.json, each with its
// sub-keys when it is an object; optional is a flag of the key, not a path.
func schemaContributes(t *testing.T, c *Contract) map[string][]string {
	t.Helper()
	s := parseSchema(t, manifestSchemaFile, c.ManifestSchema)
	out := map[string][]string{}
	for _, key := range schemaProperties(s, "/$defs/contributes") {
		out[key] = slices.DeleteFunc(schemaProperties(s, "/$defs/contributes/properties/"+key), func(k string) bool { return k == "optional" })
	}
	return out
}

// Every path of contributes in the schema belongs to exactly one point or part of
// points.yaml, and every path of points.yaml is in the schema: the panel finds the phase, the
// tiers and the danger of a contribution by its path (§3.4), and a path that is nobody's
// would let a contribution in unchecked.
func TestContributesPathsMatchPoints(t *testing.T) {
	c := load(t)
	for _, m := range contributesMismatches(contributions(t, c), schemaContributes(t, c)) {
		t.Error(m)
	}
}

// The check finds a key of contributes that lost its point: an array such as routes or hooks,
// which has no sub-keys, as well as a sub-key of an object such as ui.
func TestContributesMismatchesFindOrphans(t *testing.T) {
	for point, want := range map[string]string{
		"routes":       "contributes.routes belongs to no point",
		"hooks.before": "contributes.hooks belongs to no point",
		"ui.pages":     "contributes.ui: [pages] belong to no point or part of points.yaml",
	} {
		c := load(t)
		editItem(t, c.Points.Points, point, func(p *Point) { p.Contributes = nil })
		if got := contributesMismatches(contributions(t, c), schemaContributes(t, c)); !slices.Contains(got, want) {
			t.Errorf("%s without contributes: want %q, got %q", point, want, got)
		}
	}
}

// contributesMismatches lists what keeps the paths of points.yaml and the keys of contributes
// in the schema, each with its sub-keys, from matching one to one.
func contributesMismatches(paths map[string]Contribution, schema map[string][]string) []string {
	var out []string
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		key, sub, nested := strings.Cut(path, ".")
		subs, ok := schema[key]
		if !ok || nested && !slices.Contains(subs, sub) {
			out = append(out, fmt.Sprintf("points.yaml %s: contributes %s is not in manifest.schema.json", paths[path], path))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(schema)) {
		if m := keyMismatch(key, schema[key], paths); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// keyMismatch says what is wrong with one key of contributes: claimed whole and by part at
// once, or with no point for it or for some of its sub-keys. An array such as routes has no
// sub-keys, so only a point that claims it whole covers it.
func keyMismatch(key string, subs []string, paths map[string]Contribution) string {
	_, whole := paths[key]
	var byPart, missing []string
	for _, sub := range subs {
		if _, ok := paths[key+"."+sub]; ok {
			byPart = append(byPart, sub)
		} else {
			missing = append(missing, sub)
		}
	}
	switch {
	case whole && len(byPart) > 0:
		return fmt.Sprintf("contributes.%s is a point's as a whole and %v of it are other points'", key, byPart)
	case !whole && len(subs) == 0:
		return fmt.Sprintf("contributes.%s belongs to no point", key)
	case !whole && len(missing) > 0:
		return fmt.Sprintf("contributes.%s: %v belong to no point or part of points.yaml", key, missing)
	}
	return ""
}

// A path two points or parts claim makes the paths unreadable: the panel would not know which
// phase and tiers a contribution has.
func TestContributionsRefuseAPathClaimedTwice(t *testing.T) {
	c := load(t)
	path := "routes"
	editItem(t, c.Points.Points, "alerts", func(p *Point) { p.Contributes = &path })
	if got, err := c.Points.Contributions(); err == nil {
		t.Errorf("routes claimed by routes and alerts: got %v", got[path])
	}
}

func TestPhaseOf(t *testing.T) {
	single := Phase{Single: 2}
	byPart := Phase{Parts: map[string]int{"groups": 1, "x_events": 2}}
	for _, tc := range []struct {
		p      Phase
		key    string
		want   int
		wantOK bool
	}{
		{single, "", 2, true},
		{single, "lane", 2, true},
		{byPart, "groups", 1, true},
		{byPart, "x_events", 2, true},
		{byPart, "", 0, false},
		{byPart, "wasm", 0, false},
	} {
		if got, ok := tc.p.Of(tc.key); got != tc.want || ok != tc.wantOK {
			t.Errorf("%+v.Of(%q) = %d, %t; want %d, %t", tc.p, tc.key, got, ok, tc.want, tc.wantOK)
		}
	}
}

// A point that opens by part or by tier names its parts or tiers in phase, and the phase of
// every path of contributes can be read from its point: the panel puts a contribution of a
// phase it has not opened into inactive{phase} by it (§3.4).
func TestPointPhasesNamePartsOrTiers(t *testing.T) {
	c := load(t)
	for _, name := range c.Points.Points.Keys {
		p := c.Points.Points.Items[name]
		for _, key := range slices.Sorted(maps.Keys(p.Phase.Parts)) {
			if _, isPart := p.Parts.Get(key); !isPart && !slices.Contains(c.Points.Tiers, key) {
				t.Errorf("points.yaml %s: phase %s is neither a part nor a tier", name, key)
			}
		}
	}
	paths := contributions(t, c)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		owner := paths[path]
		if !phaseKnown(c.Points.Points.Items[owner.Point].Phase, owner.Part, c.Points.Tiers) {
			t.Errorf("points.yaml %s: contributes %s has no phase of its own", owner, path)
		}
	}
}

// phaseKnown reports a contribution whose phase its point gives: the point's one phase, its
// part's, or one by tier when the point opens by tier as a whole.
func phaseKnown(p Phase, part string, tiers []string) bool {
	if p.Parts == nil {
		return true
	}
	if _, ok := p.Parts[part]; ok {
		return true
	}
	for key := range p.Parts {
		if !slices.Contains(tiers, key) {
			return false
		}
	}
	return true
}

// size reads a size of the contract such as 16MiB in bytes.
func size(t *testing.T, s string) int64 {
	t.Helper()
	sz, err := ParseSize(s)
	if err != nil {
		t.Fatal(err)
	}
	return sz.Bytes()
}

// bundleRules are the rules of the bundle of ui.pages.
func bundleRules(t *testing.T, c *Contract) *BundleRules {
	t.Helper()
	p, _ := c.Points.Points.Get("ui.pages")
	if p.Bundle == nil {
		t.Fatal("ui.pages has no bundle")
	}
	return p.Bundle
}

// The bundle rules hold together: the body is no larger than what it unpacks to, the tar
// stream bounds the contents with room for headers, the entries bound the files, the name
// pattern compiles and takes the entry, the type table has the entry's extension and none
// of the types a frame must not run.
func TestBundleRules(t *testing.T) {
	b := bundleRules(t, load(t))
	body, unpacked, stream := size(t, b.BodyMax), size(t, b.UnpackedMax), size(t, b.StreamMax)
	if body > unpacked || unpacked >= stream || b.FilesMax <= 0 || b.EntriesMax < b.FilesMax || b.PathMax <= 0 {
		t.Errorf("body_max %s, unpacked_max %s, stream_max %s, files_max %d, entries_max %d, path_max %d",
			b.BodyMax, b.UnpackedMax, b.StreamMax, b.FilesMax, b.EntriesMax, b.PathMax)
	}
	if !slices.Equal(b.Formats, []string{"tar", "tar+gzip"}) {
		t.Errorf("formats %v", b.Formats)
	}
	name, err := regexp.Compile(b.Name)
	if err != nil || !name.MatchString(b.Entry) || !name.MatchString("assets/index-Bx9.js") {
		t.Errorf("name %q does not take %s or a Vite asset (%v)", b.Name, b.Entry, err)
	}
	if !slices.Equal(b.SegmentsDenied, []string{".", ".."}) {
		t.Errorf("segments_denied %v", b.SegmentsDenied)
	}
	if !slices.Equal(b.SegmentPrefixesDenied, []string{"._"}) {
		t.Errorf("segment_prefixes_denied %v", b.SegmentPrefixesDenied)
	}
	entryExt := b.Entry[strings.LastIndex(b.Entry, ".")+1:]
	if _, ok := b.Types.Get(entryExt); !ok {
		t.Errorf("types have no %s for the entry", entryExt)
	}
	for _, ext := range b.Types.Keys {
		if ext != strings.ToLower(ext) || slices.Contains([]string{"wasm", "xml", "xhtml", "xht", "exe"}, ext) {
			t.Errorf("types: %s", ext)
		}
	}
}

// The texts of bundle_invalid give authors the limits of points.yaml: a limit changed in one
// place only would show them the old number.
func TestBundleInvalidNamesTheLimits(t *testing.T) {
	c := load(t)
	b := bundleRules(t, c)
	e, _ := c.Errors.Errors.Get("bundle_invalid")
	unpacked, err := ParseSize(b.UnpackedMax)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := ParseSize(b.StreamMax)
	if err != nil {
		t.Fatal(err)
	}
	files, entries := strconv.Itoa(b.FilesMax), strconv.Itoa(b.EntriesMax)
	for _, lang := range []string{"ru", "en"} {
		for _, tc := range []struct {
			text  string
			wants []string
		}{
			{e.Hint[lang], []string{files, strconv.FormatInt(unpacked.N, 10)}},
			{e.Note[lang], []string{files, entries, strconv.FormatInt(unpacked.N, 10), strconv.FormatInt(stream.N, 10)}},
		} {
			for _, want := range tc.wants {
				if !strings.Contains(tc.text, want) {
					t.Errorf("bundle_invalid %s: %q has no %s", lang, tc.text, want)
				}
			}
		}
	}
}

// bundlePathTaken applies the rules of one path the way the panel reads a tar: a directory's
// name loses one dir_suffix, then the length, the pattern, the denied segments and the
// prefixes no segment starts with.
func bundlePathTaken(b *BundleRules, name *regexp.Regexp, path string, dir bool) bool {
	if dir {
		path = strings.TrimSuffix(path, b.DirSuffix)
	}
	if len(path) > b.PathMax || !name.MatchString(path) {
		return false
	}
	for _, seg := range strings.Split(path, "/") {
		denied := func(prefix string) bool { return strings.HasPrefix(seg, prefix) }
		if slices.Contains(b.SegmentsDenied, seg) || slices.ContainsFunc(b.SegmentPrefixesDenied, denied) {
			return false
		}
	}
	return true
}

// tar writes a directory as assets/, so a directory's name is checked without that slash: a
// plain tar of index.html and assets passes, while a file's name never ends with it. No
// segment ends with a dot, which Windows drops: js./app.js would unpack over js/app.js there.
// No segment starts with ._, which bsdtar on macOS takes for the metadata of the next entry.
func TestBundleDirectoryNames(t *testing.T) {
	b := bundleRules(t, load(t))
	name := regexp.MustCompile(b.Name)
	for _, tc := range []struct {
		path      string
		dir, want bool
	}{
		{"assets/", true, true},
		{"assets/img/", true, true},
		{"assets", true, true},
		{"index.html", false, true},
		{"assets/index-Bx9.js", false, true},
		{"assets/", false, false},
		{"assets//", true, false},
		{"/", true, false},
		{"./", true, false},
		{"./index.html", false, false},
		{"a/../index.html", false, false},
		{"/index.html", false, false},
		{strings.Repeat("a", b.PathMax) + "/", true, true},
		{strings.Repeat("a", b.PathMax+1), false, false},
		{"js./app.js", false, false},
		{"assets./", true, false},
		{"app.js.", false, false},
		{"v1.2/.well-known/a..b.js", false, true},
		{"._app.js", false, false},
		{"assets/._app.js", false, false},
		{"._assets/", true, false},
		{"a._b.js", false, true},
	} {
		if got := bundlePathTaken(b, name, tc.path, tc.dir); got != tc.want {
			t.Errorf("%q (directory %t): taken %t, want %t", tc.path, tc.dir, got, tc.want)
		}
	}
}

// inactive{reason} of the handshake and the consent window is one of points.yaml.
func TestInactiveReasons(t *testing.T) {
	c := load(t)
	if !slices.Equal(c.Points.InactiveReasons.Keys, []string{"phase", "unsupported"}) {
		t.Errorf("inactive_reasons %v", c.Points.InactiveReasons.Keys)
	}
	for _, r := range c.Points.InactiveReasons.Keys {
		if text := c.Points.InactiveReasons.Items[r]; text["ru"] == "" || text["en"] == "" {
			t.Errorf("inactive_reasons.%s: want ru and en", r)
		}
	}
}
