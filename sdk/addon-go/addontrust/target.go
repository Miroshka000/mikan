package addontrust

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

var (
	// rawMessageType gets a value's bytes as they are.
	rawMessageType = reflect.TypeFor[json.RawMessage]()
	// numberType gets a number's text as it is.
	numberType = reflect.TypeFor[json.Number]()
)

// targetPlans keeps the plan of each type DecodeStrict was asked to fill: types do not change
// while a program runs.
var targetPlans sync.Map // reflect.Type -> *targetPlan

// targetPlan is what DecodeStrict learns of a Go type before it reads a document into it: the
// fields of each struct type the type holds, or why it cannot fill the type.
type targetPlan struct {
	structs map[reflect.Type]structPlan
	err     error
}

// structPlan is the fields of a struct type that take part, by their JSON names.
type structPlan struct {
	index map[string]int
	// required are the names an object must have, in the order of the fields.
	required []string
}

// planFor checks t once, before any document is read into it: a type DecodeStrict cannot fill
// then fails on the first call whatever the document holds, and the fault is never laid on a
// document.
func planFor(t reflect.Type) *targetPlan {
	if cached, ok := targetPlans.Load(t); ok {
		return cached.(*targetPlan)
	}
	p := planner{structs: map[reflect.Type]structPlan{}, seen: map[reflect.Type]bool{}}
	plan := &targetPlan{structs: p.structs}
	if err := p.walk(t); err != nil {
		plan = &targetPlan{err: fmt.Errorf("addontrust: DecodeStrict cannot fill %s: %w", t, err)}
	}
	cached, _ := targetPlans.LoadOrStore(t, plan)
	return cached.(*targetPlan)
}

// planner walks a type and every type its values hold. seen ends the walk of a type that holds
// itself.
type planner struct {
	structs map[reflect.Type]structPlan
	seen    map[reflect.Type]bool
}

func (p *planner) walk(t reflect.Type) error {
	if t == rawMessageType || t == numberType || p.seen[t] {
		return nil
	}
	p.seen[t] = true
	if t.Kind() == reflect.Pointer {
		// A pointer has the methods of what it points to, and the walk of that checks them.
		return p.walkPointer(t)
	}
	if decodesItself(t) {
		return fmt.Errorf("%s has an UnmarshalJSON or UnmarshalText of its own, which DecodeStrict does not call", t)
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return nil
	case reflect.Interface:
		if t.NumMethod() != 0 {
			return fmt.Errorf("%s is an interface with methods; only an empty one is filled", t)
		}
		return nil
	case reflect.Slice:
		// encoding/json reads []byte from base64; reading it here from an array of numbers
		// instead would surprise.
		if t.Elem().Kind() == reflect.Uint8 {
			return fmt.Errorf("%s is a slice of bytes", t)
		}
		return p.walk(t.Elem())
	case reflect.Map:
		return p.walkMap(t)
	case reflect.Struct:
		return p.walkStruct(t)
	}
	return fmt.Errorf("%s is not supported (kind %s)", t, t.Kind())
}

// decodesItself says whether encoding/json would hand a value of t to a method of t's own:
// UnmarshalJSON, UnmarshalText, or json/v2's UnmarshalJSONFrom, which encoding/json calls
// when it runs on json/v2, as it does by default in the Go this module asks for. A check
// written there would be skipped here, and calling it would let a type loosen the rules. The
// methods are looked up by name, so the package builds without json/v2 too; the names are
// constants, so the linker keeps no other methods for the lookup. A pointer's method set holds
// the methods of both receivers.
func decodesItself(t reflect.Type) bool {
	pointer := reflect.PointerTo(t)
	_, fromBytes := pointer.MethodByName("UnmarshalJSON")
	_, fromDecoder := pointer.MethodByName("UnmarshalJSONFrom")
	_, fromText := pointer.MethodByName("UnmarshalText")
	return fromBytes || fromDecoder || fromText
}

// walkPointer refuses a pointer that comes back to itself, such as type P *P: filling one
// would never take a byte of the document.
func (p *planner) walkPointer(t reflect.Type) error {
	passed := map[reflect.Type]bool{}
	for e := t; e.Kind() == reflect.Pointer; e = e.Elem() {
		if passed[e] {
			return fmt.Errorf("%s points to itself", t)
		}
		passed[e] = true
	}
	return p.walk(t.Elem())
}

// walkMap walks a map's keys too: a key type with an UnmarshalText would get the key from it.
func (p *planner) walkMap(t reflect.Type) error {
	if t.Key().Kind() != reflect.String {
		return fmt.Errorf("%s has keys that are not strings", t)
	}
	if err := p.walk(t.Key()); err != nil {
		return err
	}
	return p.walk(t.Elem())
}

// walkStruct maps the JSON names of t's fields to their indexes and walks their types. Only
// the fields encoding/json fills take part.
func (p *planner) walkStruct(t reflect.Type) error {
	plan := structPlan{index: map[string]int{}}
	for i := range t.NumField() {
		f := t.Field(i)
		name, err := fieldName(f)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		if name == "" {
			continue
		}
		if _, twice := plan.index[name]; twice {
			return fmt.Errorf("%s has two fields named %q", t, name)
		}
		if err := p.walk(f.Type); err != nil {
			return fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		plan.index[name] = i
		switch option, set := f.Tag.Lookup("strict"); {
		case option == "required":
			plan.required = append(plan.required, name)
		case set:
			return fmt.Errorf("%s.%s: unknown strict tag %q", t, f.Name, option)
		}
	}
	p.structs[t] = plan
	return nil
}

// fieldName is a field's JSON name as encoding/json gives it, or "" for a field that takes
// no part. An embedded field would bring encoding/json's rules of promotion along, and the
// ,string option a second form of a number: neither is supported.
func fieldName(f reflect.StructField) (string, error) {
	if f.Anonymous {
		return "", errors.New("an embedded field is not supported")
	}
	tag := f.Tag.Get("json")
	if !f.IsExported() || tag == "-" {
		return "", nil
	}
	name, options, _ := strings.Cut(tag, ",")
	if slices.Contains(strings.Split(options, ","), "string") {
		return "", errors.New("the string option is not supported")
	}
	if name == "" {
		return f.Name, nil
	}
	return name, nil
}
