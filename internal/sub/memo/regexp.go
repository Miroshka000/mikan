package memo

import "regexp"

// patterns are the regular expressions of the settings compiled lately, by their text, with
// the error of one that does not compile: the filters of an own profile's groups, the
// DOMAIN-REGEX and PROCESS-NAME-REGEX rules and the patterns of the response rules are read
// for each profile or config made, and their text changes only when the admin saves it.
var patterns = New[string, compiled](512)

type compiled struct {
	re  *regexp.Regexp
	err error
}

// Regexp is regexp.Compile of expr, compiled once while expr stays in use. The expression is
// shared: a Regexp is safe for concurrent use.
func Regexp(expr string) (*regexp.Regexp, error) {
	if c, ok := patterns.Get(expr); ok {
		return c.re, c.err
	}
	re, err := regexp.Compile(expr)
	patterns.Add(expr, compiled{re: re, err: err})
	return re, err
}
