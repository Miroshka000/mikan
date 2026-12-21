package uibundle

import (
	"regexp"
	"slices"
	"strings"
)

// pathSeparator joins the segments of a path, as the name pattern has them.
const pathSeparator = "/"

var nameRule = regexp.MustCompile(namePattern)

// cleanPath is the path an entry's name stands for, a directory's without one dirSuffix; ok
// is false when it breaks the rules of names: the pattern, a denied segment or one that starts
// with a denied prefix, which the pattern lets through, more than PathMax bytes.
func cleanPath(name string, dir bool) (path string, ok bool) {
	path = name
	if dir {
		path = strings.TrimSuffix(path, dirSuffix)
	}
	if len(path) > PathMax || !nameRule.MatchString(path) {
		return path, false
	}
	for segment := range strings.SplitSeq(path, pathSeparator) {
		if slices.Contains(segmentsDenied, segment) || deniedPrefix(segment) {
			return path, false
		}
	}
	return path, true
}

// deniedPrefix tells a segment that starts with one of segmentPrefixesDenied.
func deniedPrefix(segment string) bool {
	return slices.ContainsFunc(segmentPrefixesDenied, func(prefix string) bool { return strings.HasPrefix(segment, prefix) })
}

// typeOf is the Content-Type of a file by the extension of its name: what follows the last
// dot of the last segment, in lower case. ok is false for a name without one or an
// extension outside the table.
func typeOf(path string) (contentType string, ok bool) {
	name := path[strings.LastIndex(path, pathSeparator)+1:]
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return "", false
	}
	contentType, ok = contentTypes[strings.ToLower(name[dot+1:])]
	return contentType, ok
}
