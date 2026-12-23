package v3auth

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

const contractDir = "../../../../spec/addons"

// contractOperation is what the matrix needs of an operation of spec/addons.
type contractOperation struct {
	Op     string `yaml:"op"`
	Scope  string `yaml:"scope"`
	Object *struct {
		Resource string `yaml:"resource"`
	} `yaml:"object"`
	ExcludedObjects []addonauth.Selector `yaml:"excluded_objects"`
}

// objectOperations are the operations of the contract that name one object.
func objectOperations(t *testing.T) []contractOperation {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(contractDir, "operations", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("operations of the contract: %v, %d files", err, len(files))
	}
	var ops []contractOperation
	for _, file := range files {
		var doc struct {
			Operations []contractOperation `yaml:"operations"`
		}
		readYAML(t, file, &doc)
		ops = append(ops, doc.Operations...)
	}
	var addonAPI struct {
		Areas []struct {
			Operations []contractOperation `yaml:"operations"`
		} `yaml:"areas"`
	}
	readYAML(t, filepath.Join(contractDir, "addon_api.yaml"), &addonAPI)
	for _, area := range addonAPI.Areas {
		ops = append(ops, area.Operations...)
	}
	return slices.DeleteFunc(ops, func(op contractOperation) bool { return op.Object == nil || op.Scope == "" })
}

func readYAML(t *testing.T, file string, into any) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	if err := yaml.Unmarshal(raw, into); err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
}

// resolverOpens is which resources a selector can open at all: the subscriber's selectors
// open subscriptions, what is of one (a report of its app) and accounts, granted opens chats, own anything an installation creates.
func resolverOpens(resource string, sel addonauth.Selector) bool {
	switch sel {
	case addonauth.SelectorAll:
		return true
	case addonauth.SelectorOwn:
		return resource != ResourceAccount && resource != ResourceChat
	case addonauth.SelectorSubject, addonauth.SelectorContacts, addonauth.SelectorSegment, addonauth.SelectorEvent:
		return resource == ResourceUser || resource == ResourceAccount || resource == ResourceAppReport
	case addonauth.SelectorGranted:
		return resource == ResourceChat
	}
	return false
}

// fullPermission is sel with every optional field class and every budget of the scope, so
// that only the object decides.
func fullPermission(s spec.Scope, sel addonauth.Selector) addonauth.Permission {
	perm := addonauth.Permission{Objects: []addonauth.Selector{sel}, Limits: map[string]int64{}}
	for _, class := range s.OptionalFields {
		perm.Fields = append(perm.Fields, addonauth.FieldClass(class))
	}
	for name := range spec.Budgets {
		perm.Limits[name] = 1 << 40
	}
	return perm
}

func objectIDs(resource string) (in, out string) {
	if resource == ResourceAccount {
		return strconv.Itoa(objInTgID), strconv.Itoa(objOutTgID)
	}
	return objInID, objOutID
}

// TestOperationSelectorObjectMatrix runs Match and Decide for every operation of the contract
// with an object, every selector of its scope and an object in and out of it: out is always
// 404 object_denied, in is let through unless the selector cannot name such an object. A
// selector the operation excludes is 403 object_denied for either object, so that refusal
// tells nothing of the object.
func TestOperationSelectorObjectMatrix(t *testing.T) {
	ops := objectOperations(t)
	if len(ops) == 0 {
		t.Fatal("no operation of the contract names an object")
	}
	for _, op := range ops {
		scope, ok := spec.Scopes[op.Scope]
		if !ok {
			t.Fatalf("%s: unknown scope %s", op.Op, op.Scope)
		}
		for _, s := range scope.Objects {
			sel := addonauth.Selector(s)
			t.Run(op.Op+"/"+string(sel), func(t *testing.T) {
				p := objPrincipal(op.Scope, sel)
				p.Grant[op.Scope] = fullPermission(scope, sel)
				in, out := objectIDs(op.Object.Resource)
				if slices.Contains(op.ExcludedObjects, sel) {
					for _, id := range []string{in, out} {
						if got := decideFor(t, p, op, id); !deniedAsExcluded(got) {
							t.Fatalf("selector the operation excludes, object %s: %+v, want 403 object_denied", id, got)
						}
					}
					return
				}
				want := resolverOpens(op.Object.Resource, sel)
				if got := decideFor(t, p, op, in); got.Allowed != want || (!want && !deniedAsMissing(got)) {
					t.Fatalf("object in the selector: %+v, want allowed=%v", got, want)
				}
				if sel == addonauth.SelectorAll {
					return
				}
				if got := decideFor(t, p, op, out); !deniedAsMissing(got) {
					t.Fatalf("object out of the selector: %+v, want 404 object_denied", got)
				}
			})
		}
	}
}

func decideFor(t *testing.T, p Principal, op contractOperation, id string) addonauth.Decision {
	t.Helper()
	m := addonauth.ObjectMatch{Selectors: objMatch(t, newObjWorld(), p, objQuery(op.Scope, op.Object.Resource, id))}
	return addonauth.Decide(addonauth.Request{
		Operation: op.Op, Tier: addonauth.TierCore, Grant: p.Grant, Object: &m,
		HasInteraction: true, HasIdempotencyKey: true,
	})
}

func deniedAsMissing(d addonauth.Decision) bool {
	return d.Code == addonauth.CodeObjectDenied && d.Status == http.StatusNotFound
}

func deniedAsExcluded(d addonauth.Decision) bool {
	return d.Code == addonauth.CodeObjectDenied && d.Status == http.StatusForbidden
}
