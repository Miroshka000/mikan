package spec

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// What an addon puts on a subscription under users:annotate (§4.3): keys of its own with short texts.
// In a segment the key is x.<ns>.<key>, ns the namespace of the publisher.

const (
	// AnnotationsMax is how many an installation has on a subscription at most.
	AnnotationsMax = 20
	// annotationMaxBytes bounds a value, in bytes of UTF-8.
	annotationMaxBytes = 256
)

var (
	annotationKey = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	// annotationName is a key as a segment names it; ns is that of manifest.schema.json.
	annotationName = regexp.MustCompile(`^x\.[a-z0-9][a-z0-9-]{1,38}\.[a-z0-9_]{1,32}$`)

	errAnnotationKey   = errors.New("expected keys of a-z, 0-9 and _, 1 to 32 characters")
	errAnnotationValue = fmt.Errorf("expected a text of at most %d bytes without NUL", annotationMaxBytes)
)

// CheckAnnotations refuses a set of annotations an addon may not have on a subscription. The error
// goes to the addon; it holds nothing of the set.
func CheckAnnotations(set map[string]string) error {
	if len(set) > AnnotationsMax {
		return fmt.Errorf("expected at most %d keys", AnnotationsMax)
	}
	for key, value := range set {
		if !annotationKey.MatchString(key) {
			return errAnnotationKey
		}
		if !annotationText(value) {
			return errAnnotationValue
		}
	}
	return nil
}

// annotationConditionsMax bounds the annotations a segment asks for: every call of the addon sends
// them to the database.
const annotationConditionsMax = 100

// CheckAnnotationConditions refuses annotations of a segment no subscription can carry.
func CheckAnnotationConditions(conditions map[string]string) error {
	if len(conditions) > annotationConditionsMax {
		return fmt.Errorf("want at most %d annotations", annotationConditionsMax)
	}
	for _, name := range slices.Sorted(maps.Keys(conditions)) {
		if !annotationName.MatchString(name) {
			return fmt.Errorf("%.80q is no annotation: want x.<ns>.<key>", name)
		}
		if !annotationText(conditions[name]) {
			return fmt.Errorf("%s: %w", name, errAnnotationValue)
		}
	}
	return nil
}

// annotationText: PostgreSQL takes no NUL in a text.
func annotationText(value string) bool {
	return len(value) <= annotationMaxBytes && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
