package addonspec

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// contributionPaths are the paths of contributes in points.yaml: path -> the point, or
// point.part, that declares it.
func contributionPaths(t *testing.T, c *Contract) map[string]string {
	t.Helper()
	out := map[string]string{}
	add := func(path *string, owner string) {
		if path == nil {
			return
		}
		if prev, dup := out[*path]; dup {
			t.Errorf("points.yaml: contributes %s is %s's and %s's", *path, prev, owner)
		}
		out[*path] = owner
	}
	for _, name := range c.Points.Points.Keys {
		p := c.Points.Points.Items[name]
		add(p.Contributes, name)
		for _, part := range p.Parts.Keys {
			add(p.Parts.Items[part].Contributes, name+"."+part)
		}
	}
	return out
}

// schemaContributes are the keys of contributes in manifest.schema.json, each with its
// sub-keys when it is an object; optional is a flag of the key, not a path.
func schemaContributes(t *testing.T, c *Contract) map[string][]string {
	t.Helper()
	s := parseSchema(t, "manifest.schema.json", c.ManifestSchema)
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
	paths := contributionPaths(t, c)
	schema := schemaContributes(t, c)
	for path, owner := range paths {
		key, sub, nested := strings.Cut(path, ".")
		subs, ok := schema[key]
		if !ok || nested && !slices.Contains(subs, sub) {
			t.Errorf("points.yaml %s: contributes %s is not in manifest.schema.json", owner, path)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(schema)) {
		_, whole := paths[key]
		var byPart, missing []string
		for _, sub := range schema[key] {
			if _, ok := paths[key+"."+sub]; ok {
				byPart = append(byPart, sub)
			} else {
				missing = append(missing, sub)
			}
		}
		switch {
		case whole && len(byPart) > 0:
			t.Errorf("contributes.%s is a point's as a whole and %v of it are other points'", key, byPart)
		case !whole && len(missing) > 0:
			t.Errorf("contributes.%s: %v belong to no point or part of points.yaml", key, missing)
		}
	}
}

// size reads a size of the contract such as 16MiB in bytes.
func size(t *testing.T, s string) int64 {
	t.Helper()
	m := regexp.MustCompile(`^([0-9]+)(B|KiB|MiB|GiB)$`).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("size %q", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n << map[string]int{"B": 0, "KiB": 10, "MiB": 20, "GiB": 30}[m[2]]
}

// The bundle rules hold together: the body is no larger than what it unpacks to, the name
// pattern compiles and takes the entry, the type table has the entry's extension and none
// of the types a frame must not run.
func TestBundleRules(t *testing.T) {
	c := load(t)
	p, _ := c.Points.Points.Get("ui.pages")
	b := p.Bundle
	if b == nil {
		t.Fatal("ui.pages has no bundle")
	}
	if size(t, b.BodyMax) > size(t, b.UnpackedMax) || b.FilesMax <= 0 || b.PathMax <= 0 {
		t.Errorf("body_max %s, unpacked_max %s, files_max %d, path_max %d", b.BodyMax, b.UnpackedMax, b.FilesMax, b.PathMax)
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
