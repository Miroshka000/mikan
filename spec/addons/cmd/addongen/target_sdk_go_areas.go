package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	addonspec "mikan/spec/addons"
)

// writeAreas writes the methods, one an operation, on a type for each tag of the document.
func (w *goWriter) writeAreas(m *sdkModel) error {
	groups := map[string][]sdkOperation{}
	for _, op := range m.Operations {
		if op.Group != sdkRuntimeGroup {
			groups[op.Group] = append(groups[op.Group], op)
		}
	}
	tags := slices.Sorted(maps.Keys(groups))
	w.b.WriteString("// Areas are the operations by their tag in the reference. A method gives nil for a success that has\n// no answer.\ntype Areas struct {\n")
	for _, tag := range tags {
		fmt.Fprintf(&w.b, "%s %s\n", sdkGoName(tag), areaType(tag))
	}
	w.b.WriteString("}\n\nfunc areasOf(c *Client) Areas {\nreturn Areas{\n")
	for _, tag := range tags {
		fmt.Fprintf(&w.b, "%s: %s{c: c},\n", sdkGoName(tag), areaType(tag))
	}
	w.b.WriteString("}\n}\n")
	for _, tag := range tags {
		if err := w.declare(areaType(tag)); err != nil {
			return fmt.Errorf("the tag %s: %w", tag, err)
		}
		fmt.Fprintf(&w.b, "\n// %s calls the operations of the tag %s.\ntype %s struct{ c *Client }\n", areaType(tag), tag, areaType(tag))
		for _, op := range groups[tag] {
			if err := w.writeMethod(op); err != nil {
				return fmt.Errorf("%s: %w", op.Op, err)
			}
		}
	}
	return nil
}

func areaType(tag string) string { return sdkGoName(tag) + "Area" }

// writeMethod writes the function that calls op: the parameters of the path, then the query, then
// the body.
func (w *goWriter) writeMethod(op sdkOperation) error {
	name := sdkGoName(op.Op)
	params := []string{"ctx context.Context"}
	var request, before []string
	if len(op.PathParams) > 0 {
		var values []string
		for _, p := range op.PathParams {
			params = append(params, sdkGoParam(p.Name)+" "+goType(p.Value, false))
			values = append(values, goText(p.Value, sdkGoParam(p.Name)))
		}
		request = append(request, "Path: []string{"+strings.Join(values, ", ")+"}")
	}
	if len(op.Query) > 0 {
		if err := w.writeQuery(name+"Query", op); err != nil {
			return err
		}
		params = append(params, "query "+name+"Query")
		request = append(request, "Query: query.values()")
	}
	switch {
	case op.Body.Kind == sdkNone:
	case op.Body.Kind == sdkRaw:
		params = append(params, "body []byte")
		request = append(request, "Body: body")
	case op.BodyOptional:
		params = append(params, "body "+goType(op.Body, true))
		before = append(before, "if body != nil {\nr.Body = body\n}\n")
	default:
		params = append(params, "body "+goType(op.Body, false))
		request = append(request, "Body: body")
	}
	w.b.WriteString("\n")
	writeComment(&w.b, "// ", methodNote(name, op))
	r := "Request{" + strings.Join(request, ", ") + "}"
	result, call := goCall(op, r)
	if len(before) > 0 {
		result, call = goCall(op, "r")
		call = "r := " + r + "\n" + strings.Join(before, "") + call
	}
	fmt.Fprintf(&w.b, "func (a %s) %s(%s) %s {\n%s\n}\n", areaType(op.Group), name, strings.Join(params, ", "), result, call)
	return nil
}

// goCall is what a method of op returns and how it makes the request r.
func goCall(op sdkOperation, r string) (result, call string) {
	switch op.Answer.Kind {
	case sdkNone:
		return "error", fmt.Sprintf("return a.c.Do(ctx, operations[%q], %s, nil)", op.Op, r)
	case sdkRaw:
		return "(*Raw, error)", fmt.Sprintf("return pointerTo[Raw](ctx, a.c, %q, %s)", op.Op, r)
	case sdkObject:
		return "(*" + op.Answer.Object + ", error)", fmt.Sprintf("return pointerTo[%s](ctx, a.c, %q, %s)", op.Answer.Object, op.Op, r)
	}
	t := goType(op.Answer, false)
	return "(" + t + ", error)", fmt.Sprintf("return valueOf[%s](ctx, a.c, %q, %s)", t, op.Op, r)
}

// goText is the expression for value, of the type v, as an address has it.
func goText(v sdkValue, value string) string {
	switch v.Kind {
	case sdkInt:
		return "strconv.FormatInt(" + value + ", 10)"
	case sdkBool:
		return "strconv.FormatBool(" + value + ")"
	}
	return value
}

// writeQuery writes the parameters of the query of op as a type. An empty string is an absent one
// for the panel, so strings are no pointers.
func (w *goWriter) writeQuery(name string, op sdkOperation) error {
	if err := w.declare(name); err != nil {
		return err
	}
	fmt.Fprintf(&w.b, "\n// %s is the query of %s; what is empty or nil is left to the panel.\ntype %s struct {\n", name, op.Op, name)
	for _, p := range op.Query {
		if note := fieldNote(p); note != "" {
			writeComment(&w.b, "\t// ", note)
		}
		fmt.Fprintf(&w.b, "\t%s %s\n", sdkGoName(p.Name), goType(p.Value, p.Value.Kind != sdkString))
	}
	fmt.Fprintf(&w.b, "}\n\nfunc (q %s) values() url.Values {\nv := url.Values{}\n", name)
	for _, p := range op.Query {
		field := "q." + sdkGoName(p.Name)
		if p.Value.Kind == sdkString {
			fmt.Fprintf(&w.b, "if %s != \"\" {\nv.Set(%q, %s)\n}\n", field, p.Name, field)
			continue
		}
		fmt.Fprintf(&w.b, "if %s != nil {\nv.Set(%q, %s)\n}\n", field, p.Name, goText(p.Value, "*"+field))
	}
	w.b.WriteString("return v\n}\n")
	return nil
}

// methodNote tells the author what the operation asks of the grant and of the call.
func methodNote(name string, op sdkOperation) string {
	notes := []string{fmt.Sprintf("%s is %s, %s %s.", name, op.Op, op.Method, op.Path)}
	if op.Scope != "" {
		notes = append(notes, "Scope "+op.Scope+".")
	}
	for _, field := range slices.Sorted(maps.Keys(op.BodyScopes)) {
		notes = append(notes, fmt.Sprintf("The field %s takes the scope %s.", field, op.BodyScopes[field]))
	}
	switch op.Lists {
	case "", addonspec.ListsNone:
	case addonspec.ListsAll:
		notes = append(notes, "Only with the selector all.")
	default:
		notes = append(notes, "A narrower selector leaves in the answer only the "+op.Lists+" it opens.")
	}
	if op.interaction {
		notes = append(notes, "Only in an interaction of the subscriber.")
	}
	if op.silent() {
		notes = append(notes, silentNote(op))
	}
	return strings.Join(notes, " ")
}

// silentNote tells when a success has no answer: whoever reads one that is not there fails after the
// change is made.
func silentNote(op sdkOperation) string {
	var when []string
	if op.Event {
		when = append(when, "when the grant opens the object by the event alone")
	}
	if len(op.Quiet) > 0 {
		when = append(when, "when the body sets nothing but "+strings.Join(op.Quiet, ", "))
	}
	if op.losesObject() {
		when = append(when, "when the call comes again under its key and the grant no longer opens the object")
	}
	return "A success has no answer " + strings.Join(when, " and ") + "."
}
