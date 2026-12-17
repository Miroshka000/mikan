package v3store

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
)

// A CHECK of 0105 takes the values v3auth names, no more and no fewer: a constant the CHECK
// lacks fails the write that stores it, and a value only the CHECK knows is one Go cannot
// name. An active grant stores an empty reason, and degraded is the state the panel works out
// from the health of an installation and never stores (§11.4). The reasons are the values of
// grant_suspended in errors.yaml as well; the contract of step 5 brings them to the panel.
func TestSchemaTakesTheValuesGoNames(t *testing.T) {
	st := openStore(t)
	for _, c := range []struct {
		constraint string
		first      string // a constant of the block in store.go that declares the values
		schemaOnly []string
		goOnly     []string
	}{
		{"addon_installs_state_check", "InstallRunning", nil, []string{string(v3auth.InstallDegraded)}},
		{"addon_installs_source_kind_check", "SourceCatalog", nil, nil},
		{"addon_grants_v3_slot_check", "SlotCurrent", nil, nil},
		{"addon_grants_v3_state_check", "GrantActive", nil, nil},
		{"addon_grants_v3_suspend_reason_check", "SuspendAdmin", []string{""}, nil},
	} {
		taken := slices.DeleteFunc(checkValues(t, st, c.constraint), func(v string) bool { return slices.Contains(c.schemaOnly, v) })
		named := slices.DeleteFunc(declaredValues(t, "../store.go", c.first), func(v string) bool { return slices.Contains(c.goOnly, v) })
		slices.Sort(taken)
		slices.Sort(named)
		if !slices.Equal(taken, named) {
			t.Errorf("%s takes %q; the constants of %s are %q", c.constraint, taken, c.first, named)
		}
	}
}

// textLiteral is a text constant as pg_get_constraintdef writes it: 'admin'::text.
var textLiteral = regexp.MustCompile(`'((?:[^']|'')*)'::text`)

// checkValues are the values a CHECK of the form "column IN (…)" lets through.
func checkValues(t *testing.T, st *store.Store, constraint string) []string {
	t.Helper()
	var def string
	err := st.DB.QueryRowContext(context.Background(), `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = $1 AND connamespace = current_schema()::regnamespace`, constraint).Scan(&def)
	if err != nil {
		t.Fatalf("%s: %v", constraint, err)
	}
	var values []string
	for _, m := range textLiteral.FindAllStringSubmatch(def, -1) {
		values = append(values, strings.ReplaceAll(m[1], "''", "'"))
	}
	if len(values) == 0 {
		t.Fatalf("%s is no list of values: %s", constraint, def)
	}
	return values
}

// declaredValues are the string values of the const block of file that declares first.
func declaredValues(t *testing.T, file, first string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST && declaresConst(gd, first) {
			return stringConsts(t, gd)
		}
	}
	t.Fatalf("%s declares no %s", file, first)
	return nil
}

func declaresConst(gd *ast.GenDecl, name string) bool {
	return slices.ContainsFunc(gd.Specs, func(s ast.Spec) bool {
		return slices.ContainsFunc(s.(*ast.ValueSpec).Names, func(n *ast.Ident) bool { return n.Name == name })
	})
}

// stringConsts are the values of a const block, every one a string literal.
func stringConsts(t *testing.T, gd *ast.GenDecl) []string {
	t.Helper()
	var values []string
	for _, spec := range gd.Specs {
		for _, v := range spec.(*ast.ValueSpec).Values {
			lit, ok := v.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Fatalf("a value of the block that is no string literal: %#v", v)
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			values = append(values, s)
		}
	}
	return values
}
