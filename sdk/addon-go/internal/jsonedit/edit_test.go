package jsonedit

import (
	"errors"
	"strings"
	"testing"
)

func TestReplace(t *testing.T) {
	const doc = "{\r\n\t\"имя\": \"Аддон \\u0416 \\\"x\\\"\",  \"a/b~c\": [1 , {\"k\" :  2 }, 3 ],\r\n" +
		"  \"z\": {\"key\":\"первый\", \"a\": {\"key\": null}} , \"key\": -1.5e3\n}\n"
	for name, c := range map[string]struct{ pointer, value, before, after string }{
		"unicode":          {"/имя", `"B"`, `"Аддон \u0416 \"x\""`, `"B"`},
		"nested":           {"/z/a/key", `"k"`, `null`, `"k"`},
		"the outer key":    {"/key", `7`, `-1.5e3`, `7`},
		"the inner key":    {"/z/key", `{"x": 1}`, `"первый"`, `{"x": 1}`},
		"escapes, a list":  {"/a~1b~0c/1/k", `true`, `2`, `true`},
		"a number, spaced": {"/a~1b~0c/0", `10`, `[1 ,`, `[10 ,`},
		"an object":        {"/a~1b~0c/1", `0`, `{"k" :  2 }`, `0`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Replace([]byte(doc), c.pointer, []byte(c.value))
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Replace(doc, c.before, c.after, 1); string(got) != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
	for _, pointer := range []string{"/none", "/z/none", "/z/key/deeper", "/a~1b~0c/3", "/a~1b~0c/01", "/a/b~c"} {
		if _, err := Replace([]byte(doc), pointer, []byte("1")); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", pointer, err)
		}
	}
	for _, c := range [][3]string{{doc, "z", "1"}, {doc, "/z", "}"}, {doc + "x", "/z", "1"}} {
		if _, err := Replace([]byte(c[0]), c[1], []byte(c[2])); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%q by %q: %v", c[1], c[2], err)
		}
	}
	if got, err := Replace([]byte(" 1 \n"), "", []byte("2")); err != nil || string(got) != " 2 \n" {
		t.Errorf("the whole document: %q, %v", got, err)
	}
}

func TestAdd(t *testing.T) {
	for doc, want := range map[string]string{
		"{\r\n  \"a\": 1,\r\n  \"b\": {\"c\": []}\r\n}\r\n": "{\r\n  \"a\": 1,\r\n  \"b\": {\"c\": []},\r\n  \"new\": {\"x\":1}\r\n}\r\n",
		`{"a":1}`:     `{"a":1,"new": {"x":1}}`,
		`{ "a":"}" }`: `{ "a":"}", "new": {"x":1} }`,
	} {
		if got, err := Add([]byte(doc), "new", []byte(`{"x":1}`)); err != nil || string(got) != want {
			t.Errorf("%q: %q, %v", doc, got, err)
		}
	}
	for _, doc := range []string{`{"new": 1}`, `{}`, `[1]`, `{"a":1`} {
		if got, err := Add([]byte(doc), "new", []byte(`1`)); err == nil {
			t.Errorf("%q: %q", doc, got)
		}
	}
}
