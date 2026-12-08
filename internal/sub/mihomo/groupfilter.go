package mihomo

import (
	"regexp"
	"slices"
	"strings"

	"mikan/internal/sub/memo"
	"mikan/internal/sub/model"
)

// groupFilter is what a group's filter, exclude-filter and exclude-type leave of the proxies,
// as mihomo applies them to the ones it takes.
type groupFilter struct {
	keep, drop []*regexp.Regexp
	dropTypes  map[string]bool
}

// filterOf reads the filters of the group g; false for a pattern Go cannot read.
func filterOf(g map[string]any) (groupFilter, bool) {
	keep, ok1 := patternsOf(str(g["filter"]))
	drop, ok2 := patternsOf(str(g["exclude-filter"]))
	f := groupFilter{keep: keep, drop: drop, dropTypes: map[string]bool{}}
	for _, t := range strings.Split(str(g["exclude-type"]), "|") {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			f.dropTypes[t] = true
		}
	}
	return f, ok1 && ok2
}

// patternsOf are the patterns of s, which mihomo separates by backticks; none for "", false
// for one Go cannot read.
func patternsOf(s string) ([]*regexp.Regexp, bool) {
	if s == "" {
		return nil, true
	}
	var out []*regexp.Regexp
	for _, part := range strings.Split(s, "`") {
		r, err := memo.Regexp(part)
		if err != nil {
			return nil, false
		}
		out = append(out, r)
	}
	return out, true
}

// takes says whether the filters leave x in the group.
func (f groupFilter) takes(x model.Proxy) bool {
	named := func(r *regexp.Regexp) bool { return r.MatchString(x.Name) }
	if len(f.keep) > 0 && !slices.ContainsFunc(f.keep, named) {
		return false
	}
	return !slices.ContainsFunc(f.drop, named) && !f.dropTypes[strings.ToLower(typeOf(x))]
}
