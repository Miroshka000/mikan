package manifest

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// pointerAddonAPI is the pointer of the range of the addon API.
const pointerAddonAPI = "/engines/addon-api"

// comparison is one comparison of a range: an operator, or none, and a version. It matches any
// text, both parts empty in the end, so what is neither is told apart.
var comparison = regexp.MustCompile(`^([<>=^~]*)\s*([0-9.]*)`)

// errUpperBound is a range bounded from above by anything but <4. 3.x only adds, so a panel has
// no reason to refuse a manifest it was fit for: with such a bound a signed manifest would fit
// the panel of the day and not the next one (§14.2).
var errUpperBound = fmt.Errorf("the only upper bound of the addon API is <%d", protocol+1)

// oldestMinor reads a range of the addon API and gives the lowest N of the versions 3.N in it.
// A range is comparisons that all must hold, over 3.N or 3.N.P: >=, > and ^, which is >= with
// <4, bound it from below, <4 from above. What bounds it from above in any other way, a version
// without an operator included, is refused whatever version the panel has.
func oldestMinor(text string) (int, error) {
	rest := strings.TrimSpace(text)
	if rest == "" {
		return 0, errors.New("want a range of the addon API such as >=3.0 <4")
	}
	oldest := 0
	for rest != "" {
		m := comparison.FindStringSubmatch(rest)
		minor, err := lowestOf(m[1], m[2])
		if err != nil {
			return 0, err
		}
		oldest = max(oldest, minor)
		rest = strings.TrimSpace(rest[len(m[0]):])
	}
	return oldest, nil
}

// lowestOf is the lowest N of 3.N one comparison takes.
func lowestOf(operator, version string) (int, error) {
	v, err := readVersion(version)
	if err != nil {
		return 0, err
	}
	switch operator {
	case "<":
		if v != (apiNumber{major: protocol + 1}) {
			return 0, errUpperBound
		}
		return 0, nil
	case ">=", ">", "^":
	default:
		return 0, errUpperBound
	}
	if v.major != protocol {
		return 0, fmt.Errorf("the versions of the addon API are %d.N", protocol)
	}
	if operator == ">" && !strings.Contains(version, ".") {
		return 0, fmt.Errorf("name the minor: >%d reads as above %d.0 and as above every %d.N", protocol, protocol, protocol)
	}
	if operator == ">" || v.patch > 0 {
		// The API has no patches: 3.N+1 is the first version above 3.N, and above 3.N.P.
		return v.minor + 1, nil
	}
	return v.minor, nil
}

// apiNumber is a version of a range, a part left out being 0.
type apiNumber struct{ major, minor, patch int }

// readVersion reads 3, 3.N or 3.N.P.
func readVersion(text string) (apiNumber, error) {
	parts := strings.Split(text, ".")
	if len(parts) > 3 {
		return apiNumber{}, fmt.Errorf("%q: want %d.N or %d.N.P", text, protocol, protocol)
	}
	var v apiNumber
	for i, into := range []*int{&v.major, &v.minor, &v.patch}[:len(parts)] {
		n, err := strconv.ParseUint(parts[i], 10, 31)
		if err != nil || strconv.FormatUint(n, 10) != parts[i] {
			return apiNumber{}, fmt.Errorf("%q: want %d.N or %d.N.P in decimal, without zeros in front", text, protocol, protocol)
		}
		*into = int(n)
	}
	return v, nil
}
