package proto

import (
	"reflect"
	"testing"
)

// The listener is a copy of the template: what the node changes in it does not reach the
// template, and the values stay as they were read, without a trip through JSON.
func TestListenerCopiesTheTemplate(t *testing.T) {
	priv, _ := realityKey(t)
	tpl := mustParse(t, "type: vless\nxhttp-config:\n  path: /x\n  reuse-settings:\n    max-connections: 8\n"+
		"reality-config:\n  dest: www.microsoft.com:443\n  private-key: "+priv+"\n  short-id: [a1b2]\n  server-names: [www.microsoft.com]\n")
	before := tpl.Clone()
	l, err := Listener(tpl, "n", "", "443", slots, Cert{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	x := l["xhttp-config"].(map[string]any)
	if n, ok := x["reuse-settings"].(map[string]any)["max-connections"].(int); !ok || n != 8 {
		t.Fatalf("a number of the template changed its type: %#v", x["reuse-settings"])
	}
	x["path"] = "/changed"
	x["reuse-settings"].(map[string]any)["max-connections"] = 1
	rc := l["reality-config"].(map[string]any)
	rc["server-names"].([]any)[0] = "changed.example"
	if !reflect.DeepEqual(tpl, before) {
		t.Fatalf("the listener shares the template's maps or lists:\n%v\n%v", tpl, before)
	}
}
