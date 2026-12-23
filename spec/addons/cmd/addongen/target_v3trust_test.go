package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// v3TrustOf writes the package's file from the contract after change.
func v3TrustOf(t *testing.T, change func(c *addonspec.Contract)) (string, error) {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	change(c)
	files, err := renderV3Trust(c)
	return string(files[v3TrustFile]), err
}

// The limits, terms and forms the panel reads documents by are the contract's, and what it could
// not hold stops the generator: a form two schemas write in two ways, one no schema has, a
// document without a limit.
func TestV3TrustFollowsTheContract(t *testing.T) {
	src, err := v3TrustOf(t, func(c *addonspec.Contract) {
		doc := c.Trust.Documents.Items["source_index"]
		doc.MaxBytes, doc.ExpiresMaxDays = 77, 12
		c.Trust.Documents.Items["source_index"] = doc
		c.Trust.ClockSkewS = 60
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"clockSkew = 60 * time.Second", "maxBytes: 77", "term: 12 * day", "context: addontrust.ContextSourceIndex"} {
		if !strings.Contains(src, want) {
			t.Errorf("no %q in the file", want)
		}
	}

	replace := func(name, old, with string) func(c *addonspec.Contract) {
		return func(c *addonspec.Contract) {
			changed := bytes.Replace(c.TrustSchemas[name], []byte(old), []byte(with), 1)
			if bytes.Equal(changed, c.TrustSchemas[name]) || !json.Valid(changed) {
				t.Fatalf("%s has no %s", name, old)
			}
			c.TrustSchemas[name] = changed
		}
	}
	for name, change := range map[string]func(c *addonspec.Contract){
		"one form in two ways":     replace("trust/source_index.schema.json", `"pattern": "^[0-9a-f]{64}$"`, `"pattern": "^[0-9A-F]{64}$"`),
		"a form no schema has":     func(c *addonspec.Contract) { delete(c.TrustSchemas, "trust/catalog_index.schema.json") },
		"a pattern Go cannot read": replace("trust/addon_doc.schema.json", `"^[0-9a-f]{40}([0-9a-f]{24})?$"`, `"^(?=x)$"`),
		"a source without a form":  replace("trust/addon_doc.schema.json", `"commit": {"type": "string", "pattern"`, `"commit": {"type": "string", "title"`),
		"a schema that is no JSON": func(c *addonspec.Contract) { c.TrustSchemas["trust/addon_doc.schema.json"] = json.RawMessage(`{`) },
		"a document without a limit": func(c *addonspec.Contract) {
			doc := c.Trust.Documents.Items["addon_doc"]
			doc.MaxBytes = 0
			c.Trust.Documents.Items["addon_doc"] = doc
		},
		"no tolerance for the clock": func(c *addonspec.Contract) { c.Trust.ClockSkewS = 0 },
	} {
		if _, err := v3TrustOf(t, change); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
