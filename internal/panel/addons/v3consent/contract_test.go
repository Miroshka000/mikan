package v3consent

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"testing"

	"mikan/internal/panel/addons/spec"
)

// The contract grows in 3.x: what the window says in its own words, or lays out by a rule of its
// own, is held to it here.

// Every budget of a scope has a title, and a list is of tariffs and a range of prices, as the
// window has nothing else to offer for one.
func TestEveryBudgetOfAScopeIsKnown(t *testing.T) {
	for _, name := range spec.ScopeNames {
		for _, l := range spec.Scopes[name].Limits {
			b := spec.Budgets[l.Name]
			if title := budgetTitles[l.Name]; title.Ru == "" || title.En == "" {
				t.Errorf("%s: the budget %s has no title", name, l.Name)
			}
			if b.Kind == kindList && b.Unit != "tariff_ids" || b.Kind == kindRange && b.Unit != "minor_currency" {
				t.Errorf("%s: %s is a %s of %s", name, l.Name, b.Kind, b.Unit)
			}
			numbered := spec.WithDefaults(spec.Permission{Scope: name}, spec.TierLocal).Limits
			if _, ok := numbered[l.Name]; !ok && b.Kind != kindList && b.Kind != kindRange {
				t.Errorf("%s: %s has neither a number nor a choice", name, l.Name)
			}
		}
	}
}

// Every selector the admin picks from and every class of fields he drops has words of its own.
func TestEveryChoiceIsNamed(t *testing.T) {
	for _, name := range spec.ScopeNames {
		s := spec.Scopes[name]
		for _, class := range s.OptionalFields {
			if fieldTitles[class] == (spec.Text{}) {
				t.Errorf("%s: the class %s has no title", name, class)
			}
		}
		if len(s.Objects) < 2 {
			continue
		}
		for _, objects := range s.Objects {
			for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
				if title := selectorTitle(objects, lang); title == "" || lang == spec.LangRu && title == string(objects) {
					t.Errorf("%s: the selector %s reads %q in %s", name, objects, title, lang)
				}
			}
		}
	}
}

// Every capability of a payment adapter the schema of the manifest takes has words: two of them
// open the buyer's data.
func TestEveryCapabilityReads(t *testing.T) {
	b, err := os.ReadFile("../../../../spec/addons/manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs struct {
			Contributes struct {
				Properties struct {
					Payment struct {
						Properties struct {
							Capabilities struct {
								Items struct {
									Enum []string `json:"enum"`
								} `json:"items"`
							} `json:"capabilities"`
						} `json:"properties"`
					} `json:"payment"`
				} `json:"properties"`
			} `json:"contributes"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	names := schema.Defs.Contributes.Properties.Payment.Properties.Capabilities.Items.Enum
	if len(names) != len(capabilityTexts) || slices.ContainsFunc(names, func(name string) bool { return capabilityTexts[name] == (spec.Text{}) }) {
		t.Errorf("the schema takes %q, the window has words for %v", names, capabilityTexts)
	}
}

// diffAxes are the constants of spec.DiffAxis, read from its source: a new axis without words
// would close the window of every update that moves along it.
func diffAxes(t *testing.T) []spec.DiffAxis {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../spec/diff.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var axes []spec.DiffAxis
	ast.Inspect(file, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if of, ok := v.Type.(*ast.Ident); !ok || of.Name != "DiffAxis" {
			return true
		}
		for _, value := range v.Values {
			name, err := strconv.Unquote(value.(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			axes = append(axes, spec.DiffAxis(name))
		}
		return true
	})
	return axes
}
