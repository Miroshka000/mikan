package model

import (
	"slices"
	"testing"
)

func TestDecodeTags(t *testing.T) {
	for raw, want := range map[string][]string{
		`["vip","new"]`: {"vip", "new"},
		`[]`:            {},
		`null`:          {},
		``:              {},
		`vip,new`:       {},
		`["vip",5]`:     {},
	} {
		if got := DecodeTags(raw); got == nil || !slices.Equal(got, want) {
			t.Errorf("%q reads as %#v, want %#v", raw, got, want)
		}
	}
}
