package certcheck

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// codesShownByTheirError are shown by the web from the CA's own error code in params.error
// (web/src/components/acme.tsx, AcmeProblem), not as certCheck.<code>.
var codesShownByTheirError = map[string]bool{"acme_error": true, "node_acme_error": true}

// Every finding of the check reaches the admin as words in both languages: the drawer of the
// check (web/src/components/acme.tsx) shows the bare code when certCheck.<code> has no text.
func TestFindingsHaveTexts(t *testing.T) {
	codes := findingCodes(t, "certcheck.go")
	if len(codes) < 30 {
		t.Fatalf("certcheck.go gives %d codes as findingCodes sees them: it writes them another way now", len(codes))
	}
	root := filepath.Join("..", "..", "..")
	for _, lang := range []string{"ru", "en"} {
		raw, err := os.ReadFile(filepath.Join(root, "web", "src", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			CertCheck map[string]any `json:"certCheck"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s.json: %v", lang, err)
		}
		for _, code := range codes {
			if text, _ := f.CertCheck[code].(string); text == "" && !codesShownByTheirError[code] {
				t.Errorf("no certCheck.%s in %s.json", code, lang)
			}
		}
	}
}

// findingCodes are the codes file gives its findings: a CertCheck literal's Code, a string
// set to a finding's Code, and a verdict's code.
func findingCodes(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				codes[s] = true
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Code" {
				add(n.Value)
			}
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Code" && len(n.Rhs) == len(n.Lhs) {
					add(n.Rhs[i])
				}
			}
		case *ast.CompositeLit:
			if typ, ok := n.Type.(*ast.Ident); ok && typ.Name == "verdict" && len(n.Elts) > 1 {
				add(n.Elts[1])
			}
		}
		return true
	})
	return slices.Sorted(maps.Keys(codes))
}
