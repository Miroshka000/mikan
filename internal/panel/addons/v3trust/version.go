package v3trust

import (
	"cmp"
	"strings"
)

// compareVersions orders two versions of an addon by the precedence of SemVer 2.0 (§11): below
// zero when a comes before b. Both have the form of the schemas (formVersion). Numbers are
// compared as text, however long, and zeros in front of a number of a pre-release, which SemVer
// has not and the schemas let through, count for nothing.
func compareVersions(a, b string) int {
	coreA, preA := splitVersion(a)
	coreB, preB := splitVersion(b)
	if c := compareIdentifiers(coreA, coreB); c != 0 {
		return c
	}
	switch {
	case preA == preB:
		return 0
	case preA == "":
		return 1 // a release comes after its pre-releases
	case preB == "":
		return -1
	}
	return compareIdentifiers(preA, preB)
}

// splitVersion cuts a version into its numbers and its pre-release; the build after + has no say
// in the order.
func splitVersion(v string) (core, pre string) {
	v, _, _ = strings.Cut(v, "+")
	core, pre, _ = strings.Cut(v, "-")
	return core, pre
}

// compareIdentifiers orders two lists of identifiers joined by dots: one by one, and the shorter
// list first when all it has are equal.
func compareIdentifiers(a, b string) int {
	listA, listB := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(listA), len(listB)) {
		if c := compareIdentifier(listA[i], listB[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(listA), len(listB))
}

// compareIdentifier orders two numbers by value and any two others by their ASCII; a number comes
// before what is none.
func compareIdentifier(a, b string) int {
	numA, numB := isNumber(a), isNumber(b)
	switch {
	case numA && numB:
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	case numA:
		return -1
	case numB:
		return 1
	}
	return strings.Compare(a, b)
}

func isNumber(s string) bool { return strings.Trim(s, "0123456789") == "" }
