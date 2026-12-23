package uibundle

import (
	"strings"
	"testing"
)

// A header's name field holds every byte the name pattern takes in a path: a pattern of the
// contract that took one more byte would otherwise refuse, by the header, the bundles it
// lets through.
func TestNameBytesHoldThePattern(t *testing.T) {
	for c := range rune(128) {
		if nameRule.MatchString("a"+string(c)+"a.js") && !strings.ContainsRune(nameBytes, c) {
			t.Errorf("the pattern takes %q, nameBytes do not", c)
		}
	}
}
