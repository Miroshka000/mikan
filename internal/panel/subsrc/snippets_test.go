package subsrc

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	submodel "mikan/internal/sub/model"
)

func TestExpandSnippets(t *testing.T) {
	snippets := map[string]string{
		"ru_rules": "- DOMAIN-SUFFIX,ru,DIRECT\n- GEOIP,RU,DIRECT",
		"nested":   "- DOMAIN-SUFFIX,by,DIRECT\n{{snippet:ru_rules}}",
		"loop_a":   "{{snippet:loop_b}}",
		"loop_b":   "{{snippet:loop_a}}",
	}

	src := "rules:\n  {{snippet:nested}}\n  - MATCH,PROXY\n"
	got, err := ExpandSnippets(src, snippets)
	if err != nil {
		t.Fatal(err)
	}
	want := "rules:\n  - DOMAIN-SUFFIX,by,DIRECT\n  - DOMAIN-SUFFIX,ru,DIRECT\n  - GEOIP,RU,DIRECT\n  - MATCH,PROXY\n"
	if got != want {
		t.Fatalf("expanded:\n%s\nwant:\n%s", got, want)
	}

	// Unknown snippet -> TemplateError
	_, err = ExpandSnippets("rules:\n  {{snippet:missing}}\n", snippets)
	var te *submodel.TemplateError
	if !errors.As(err, &te) || te.Code != "template_snippet_unknown" {
		t.Fatalf("missing snippet err = %v", err)
	}

	// Cycle detection -> TemplateError
	_, err = ExpandSnippets("{{snippet:loop_a}}", snippets)
	if !errors.As(err, &te) || te.Code != "template_snippet_cycle" {
		t.Fatalf("cycle err = %v", err)
	}

	// No placeholder -> unchanged without touching snippets
	plain := "rules:\n  - MATCH,DIRECT\n"
	unchanged, err := ExpandSnippets(plain, nil)
	if err != nil || !strings.EqualFold(unchanged, plain) {
		t.Fatalf("plain changed: %q %v", unchanged, err)
	}

	// Standalone placeholder with trailing spaces keeps indentation
	trailing, err := ExpandSnippets("rules:\n  {{snippet:ru_rules}}  \n", snippets)
	if err != nil || trailing != "rules:\n  - DOMAIN-SUFFIX,ru,DIRECT\n  - GEOIP,RU,DIRECT\n" {
		t.Fatalf("trailing spaces expand = %q, %v", trailing, err)
	}

	// Indentation pushing expanded template past MaxTemplateSize must error
	bigLine := strings.Repeat("a\n", 1000)
	nearLimit := strings.Repeat("x", MaxTemplateSize-len(bigLine)-10)
	_, err = ExpandSnippets(nearLimit+"\n  {{snippet:big}}\n", map[string]string{"big": bigLine})
	if !errors.As(err, &te) || te.Code != "template_size" {
		t.Fatalf("expected template_size, got %v", err)
	}

	// Trailing CRLF stripped from a snippet must not count against remaining output budget
	fitPrefix := strings.Repeat("x", MaxTemplateSize-len("abc")-1)
	if gotTrim, err := ExpandSnippets(fitPrefix+"{{snippet:pad}}", map[string]string{"pad": "abc\r\n"}); err != nil || gotTrim != fitPrefix+"abc" {
		t.Fatalf("expected stripped snippet to fit within limit, got err=%v", err)
	}
}

// Snippets that include snippets stop at MaxSnippetDepth: each level copies what the ones
// below it made, so a long chain costs every expansion its length once per level.
func TestExpandSnippetsDepth(t *testing.T) {
	chain := func(n int) map[string]string {
		s := map[string]string{"s0": "- MATCH,DIRECT"}
		for i := 1; i <= n; i++ {
			s["s"+strconv.Itoa(i)] = "{{snippet:s" + strconv.Itoa(i-1) + "}}"
		}
		return s
	}
	top := "{{snippet:s" + strconv.Itoa(MaxSnippetDepth) + "}}"
	if got, err := ExpandSnippets(top, chain(MaxSnippetDepth)); err != nil || got != "- MATCH,DIRECT" {
		t.Fatalf("%d levels: %q, %v", MaxSnippetDepth, got, err)
	}
	deeper := "{{snippet:s" + strconv.Itoa(MaxSnippetDepth+1) + "}}"
	var te *submodel.TemplateError
	if _, err := ExpandSnippets(deeper, chain(MaxSnippetDepth+1)); !errors.As(err, &te) || te.Code != "template_snippet_depth" || te.Detail != strconv.Itoa(MaxSnippetDepth) {
		t.Fatalf("%d levels: %v", MaxSnippetDepth+1, err)
	}
}
