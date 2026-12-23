package main

import (
	"flag"
	"strings"
	"testing"
)

var updateSDKGolden = flag.Bool("update", false, "write the clients of testdata/sdk anew")

func TestSDKGoGolden(t *testing.T) {
	files, err := sdkGoFiles(sdkTestModel(t), map[string]bool{"Client": true})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "go", files)
}

// A name the code written by hand has, or one two parts of the document make, stops the generator.
func TestSDKGoNamesAreUsedOnce(t *testing.T) {
	taken, err := handWrittenNames(sdkGoAPIDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Client", "Error", "ErrScope", "New", "Raw", "Operation"} {
		if !taken[name] {
			t.Errorf("%s is not seen in %s", name, sdkGoAPIDir)
		}
	}
	for name, change := range map[string]func(*sdkModel){
		"Error":      func(m *sdkModel) { m.Types[0].Name = "Error" },
		"ThingsArea": func(m *sdkModel) { m.Types[0].Name = "ThingsArea" },
		"a-b":        func(m *sdkModel) { m.Types[0].Fields = []sdkField{{Name: "a_b"}, {Name: "a-b"}} },
		`"2D"`:       func(m *sdkModel) { m.Types[0].Name = "2D" },
	} {
		m := sdkTestModel(t)
		change(m)
		if _, err := sdkGoFiles(m, taken); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
