package main

import (
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// reservedModel is the synthetic model with words Python and TypeScript keep for themselves where a
// name of the API may have them.
func reservedModel(t *testing.T) *sdkModel {
	t.Helper()
	m := sdkTestModel(t)
	text := sdkValue{Kind: sdkString}
	for i, op := range m.Operations {
		switch op.Op {
		case "act-account":
			m.Operations[i].PathParams[0].Name = "class"
		case "update-part":
			m.Operations[i].PathParams[1].Name = "body"
		case "list-things":
			m.Operations[i].Query = append(m.Operations[i].Query, sdkField{Name: "from", Value: text}, sdkField{Name: "default", Value: text}, sdkField{Name: "key", Value: text})
		case "delete-thing":
			m.Operations[i].Op = "delete"
		}
	}
	for i, typ := range m.Types {
		if typ.Name == "Part" {
			m.Types[i].Fields = append(m.Types[i].Fields, sdkField{Name: "from", Value: text, Required: true}, sdkField{Name: "class", Value: text}, sdkField{Name: "default", Value: text})
		}
	}
	return m
}

// renderSDK is what the target writes from the contract.
func renderSDK(t *testing.T, name string) map[string][]byte {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(targets, func(one target) bool { return one.name == name })
	if i < 0 {
		t.Fatalf("no target %s", name)
	}
	files, err := targets[i].render(c)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// writeClient puts generated files and the check of the language in testdata into one folder.
func writeClient(t *testing.T, dir string, files map[string][]byte, check string) {
	t.Helper()
	src, err := os.ReadFile(check)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	files = maps.Clone(files)
	files[filepath.Base(check)] = src
	for p, b := range files {
		if err := os.WriteFile(filepath.Join(dir, path.Base(p)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func runIn(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

// Every client has the same operations in its table and a method for each but those of the runtime.
func TestSDKClientsHaveTheSameOperations(t *testing.T) {
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadSDKModel(c)
	if err != nil {
		t.Fatal(err)
	}
	var table, called []string
	for _, op := range m.Operations {
		table = append(table, op.Op)
		if op.Group != sdkRuntimeGroup {
			called = append(called, op.Op)
		}
	}
	for name, client := range map[string]struct{ target, table, calls string }{
		"Go":         {"sdk-go", `\{ID: +"([^"]+)"`, `(?:operations\[|a\.c, )"([^"]+)"`},
		"TypeScript": {"sdk-ts", `\{ id: "([^"]+)"`, `op: OPERATIONS\["([^"]+)"\]`},
		"Python":     {"sdk-py", `\n        id="([^"]+)"`, `op=OPERATIONS\["([^"]+)"\]`},
	} {
		all := string(slices.Concat(slices.Collect(maps.Values(renderSDK(t, client.target)))...))
		for what, one := range map[string]struct {
			pattern string
			want    []string
		}{"the table": {client.table, table}, "the methods": {client.calls, called}} {
			var got []string
			for _, found := range regexp.MustCompile(one.pattern).FindAllStringSubmatch(all, -1) {
				got = append(got, found[1])
			}
			slices.Sort(got)
			if !slices.Equal(got, one.want) {
				t.Errorf("%s: %s has %d operations, want %d", name, what, len(got), len(one.want))
			}
		}
	}
}

// Two names of the document that make one name of a client stop the generator, and so does a schema
// with a name the generated file has already.
func TestSDKClientNamesAreUsedOnce(t *testing.T) {
	for name, change := range map[string]func(*sdkModel){
		"Caller":     func(m *sdkModel) { m.Types[0].Name = "Caller" },
		"ThingsArea": func(m *sdkModel) { m.Types[0].Name = "ThingsArea" },
		"act_account": func(m *sdkModel) {
			again := m.Operations[0]
			again.Op = "act.account"
			m.Operations = append(m.Operations, again)
		},
	} {
		for language, write := range map[string]func(*sdkModel) (map[string][]byte, error){"ts": sdkTSFiles, "py": sdkPyFiles} {
			m := sdkTestModel(t)
			change(m)
			_, err := write(m)
			if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), "actAccount", "act_account"), "the name "+name+" is taken") {
				t.Errorf("%s, %s: %v", language, name, err)
			}
		}
	}
}
