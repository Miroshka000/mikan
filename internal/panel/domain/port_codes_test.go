package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"
)

// Every kind of PortHolder declared in ports.go has the API's codes, as an inbound and as the
// subscription port are told: a kind added without them would reach the admin as an empty
// code. The API's texts for the codes are TestErrorCodesHaveTexts' (internal/panel/api).
func TestEveryPortKindHasCodes(t *testing.T) {
	declared := declaredPortKinds(t)
	slices.Sort(declared)
	if !slices.Equal(declared, PortKinds()) {
		t.Fatalf("ports.go declares the kinds %v, portCodes has %v", declared, PortKinds())
	}
	for _, k := range declared {
		if h := (PortHolder{Kind: k}); h.Code() == "" || h.SubCode() == "" {
			t.Errorf("kind %q: code %q, subscription port's code %q", k, h.Code(), h.SubCode())
		}
	}
}

// declaredPortKinds are the values of the const block in ports.go that declares PortInbound.
func declaredPortKinds(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "ports.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST || !declares(gd, "PortInbound") {
			continue
		}
		var kinds []string
		for _, spec := range gd.Specs {
			for _, v := range spec.(*ast.ValueSpec).Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("a kind of PortHolder that is not a string literal: %#v", v)
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				kinds = append(kinds, s)
			}
		}
		return kinds
	}
	t.Fatal("ports.go declares no PortInbound")
	return nil
}

func declares(gd *ast.GenDecl, name string) bool {
	return slices.ContainsFunc(gd.Specs, func(s ast.Spec) bool {
		return slices.ContainsFunc(s.(*ast.ValueSpec).Names, func(n *ast.Ident) bool { return n.Name == name })
	})
}
