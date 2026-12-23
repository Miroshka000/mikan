package settings

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/layer"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

func TestValues(t *testing.T) {
	form := &manifest.Settings{Properties: map[string]*manifest.Field{
		"days": {Type: "integer"}, "whole": {Type: "integer"}, "big": {Type: "integer"}, "rate": {Type: "number"}, "on": {Type: "boolean"},
		"text": {Type: "string"}, "mode": {Enum: []any{"a"}}, "hosts": {Type: "array"}, "empty": {Type: "integer"},
	}}
	saved := &layer.SavedSettings{}
	if err := json.Unmarshal([]byte(`{"values": {"days": 7, "whole": 7.0, "big": 9007199254740993, "rate": 1.5, "on": true, "text": "t", "mode": "a", "hosts": ["h"]}}`), saved); err != nil {
		t.Fatal(err)
	}
	v := New(form, func() *layer.SavedSettings { return saved })
	if v.Int("days") != 7 || v.Int("whole") != 7 || v.Int("big") != 9007199254740993 || v.Int("empty") != 0 || v.Float("rate") != 1.5 || v.Float("days") != 7 ||
		!v.Bool("on") || v.String("text") != "t" || v.String("mode") != "a" || !slices.Equal(v.Strings("hosts"), []string{"h"}) {
		t.Error("a value is not what the admin saved")
	}
	if !v.Has("days") || v.Has("empty") {
		t.Error("Has does not tell a field without a value")
	}
	out := struct {
		Days  int64 `json:"days"`
		Empty int64 `json:"empty"`
	}{Empty: 5}
	if err := v.Decode(&out); err != nil || out.Days != 7 || out.Empty != 5 {
		t.Errorf("Decode gives %+v, %v", out, err)
	}
	if err := (Values{}).Decode(&out); err != nil {
		t.Errorf("an addon without settings: %v", err)
	}
	for name, read := range map[string]func(){"no field": func() { v.Int("dyas") }, "another type": func() { v.Bool("days") }} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s reads as an empty one", name)
				}
			}()
			read()
		}()
	}
}
