package spec

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckAnnotations(t *testing.T) {
	keys := func(n int) map[string]string {
		set := map[string]string{}
		for i := range n {
			set[fmt.Sprintf("k%d", i)] = "v"
		}
		return set
	}
	for _, c := range []struct {
		name string
		set  map[string]string
		ok   bool
	}{
		{"none", nil, true},
		{"20 keys", keys(20), true},
		{"21 keys", keys(21), false},
		{"every character of a key", map[string]string{"a_z09": ""}, true},
		{"a key of 32", map[string]string{strings.Repeat("k", 32): "v"}, true},
		{"a key of 33", map[string]string{strings.Repeat("k", 33): "v"}, false},
		{"no key", map[string]string{"": "v"}, false},
		{"a capital", map[string]string{"Tier": "v"}, false},
		{"another's name", map[string]string{"x.other.tier": "v"}, false},
		{"a key that ends a line", map[string]string{"tier\n": "v"}, false},
		{"256 bytes", map[string]string{"k": strings.Repeat("я", 128)}, true},
		{"257 bytes", map[string]string{"k": strings.Repeat("я", 128) + "a"}, false},
		{"a NUL", map[string]string{"k": "a\x00b"}, false},
		{"no UTF-8", map[string]string{"k": "\xff"}, false},
	} {
		if err := CheckAnnotations(c.set); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCheckAnnotationConditions(t *testing.T) {
	many := map[string]string{}
	for i := range annotationConditionsMax + 1 {
		many[fmt.Sprintf("x.acme.k%d", i)] = "v"
	}
	for _, c := range []struct {
		name string
		set  map[string]string
		ok   bool
	}{
		{"none", nil, true},
		{"one with an equals sign in its value", map[string]string{"x.acme-2.tier": "a=b"}, true},
		{"a key without its namespace", map[string]string{"tier": "gold"}, false},
		{"an equals sign in the name", map[string]string{"x.acme.tier=a": "b"}, false},
		{"any key", map[string]string{"x.acme.*": "gold"}, false},
		{"a value too long", map[string]string{"x.acme.tier": strings.Repeat("a", 257)}, false},
		{"too many", many, false},
	} {
		if err := CheckAnnotationConditions(c.set); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
