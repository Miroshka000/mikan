package netfetch

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// What a secret takes from the settings is filled in from the saved values: hosts of fields that
// open them, texts and whole numbers as they are written.
func TestSecretOf(t *testing.T) {
	var form manifest.Settings
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{
		"crm": {"type":"string","format":"url","x-mikan-egress":true},
		"region": {"type":"string"}, "account": {"type":"integer"}, "flag": {"type":"boolean"}}}`), &form); err != nil {
		t.Fatal(err)
	}
	setting := func(name string) manifest.Value { return manifest.Value{Setting: name} }
	sign := &manifest.SigV4{Service: "s3", Region: setting("region"), KeyID: setting("account")}
	m := &manifest.Manifest{Settings: &form, Secrets: map[string]manifest.Secret{
		"sign":  {Hosts: []manifest.Value{constant("API.Example.com."), setting("crm")}, Inject: &manifest.Inject{SigV4: sign}, Delivery: manifest.DeliveryRef},
		"basic": {Inject: &manifest.Inject{Basic: &manifest.Basic{User: setting("account")}}, Delivery: manifest.DeliveryValue},
		"plain": {},
	}}
	values := map[string]any{"crm": "https://CRM.example.net/x", "region": "eu", "account": json.Number("9007199254740993"), "flag": true}
	for name, want := range map[string]Secret{
		"sign": {Hosts: []string{"api.example.com", "crm.example.net"},
			Inject: &manifest.Inject{SigV4: &manifest.SigV4{Service: "s3", Region: constant("eu"), KeyID: constant("9007199254740993")}}},
		"basic": {Delivered: true, Inject: &manifest.Inject{Basic: &manifest.Basic{User: constant("9007199254740993")}}},
		"plain": {},
	} {
		if got, err := SecretOf(m, values, m.Settings.OpenedHosts(values), name); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
	}
	if sign.Region.Setting != "region" {
		t.Error("the manifest itself changed")
	}
	// Settings not saved yet: no host of theirs, and an empty place.
	got, err := SecretOf(m, nil, nil, "sign")
	if err != nil || !reflect.DeepEqual(got.Hosts, []string{"api.example.com"}) || got.Inject.SigV4.Region != constant("") {
		t.Errorf("without values: %+v, %v", got, err)
	}
	// An addon without a form.
	bare := &manifest.Manifest{Secrets: map[string]manifest.Secret{"key": {Hosts: []manifest.Value{constant("api.example.com")}, Inject: &manifest.Inject{Query: "k"}}}}
	if got, err := SecretOf(bare, nil, nil, "key"); err != nil || !reflect.DeepEqual(got, Secret{Hosts: []string{"api.example.com"}, Inject: &manifest.Inject{Query: "k"}}) {
		t.Errorf("without a form: %+v, %v", got, err)
	}
	var e *Error
	if _, err := SecretOf(m, values, nil, "nothing"); !errors.As(err, &e) || e.Code != addonauth.CodeSecretUnknown || e.Value != "nothing" {
		t.Errorf("an unknown one: %v", err)
	}
}

func TestSettingText(t *testing.T) {
	for _, tt := range []struct {
		value any
		want  string
	}{
		{"AC1", "AC1"}, {json.Number("42"), "42"}, {json.Number("4.5"), ""}, {json.Number("7.0"), "7"}, {json.Number("-0"), "0"}, {float64(42), "42"}, {float64(1e15), "1000000000000000"},
		{4.5, ""}, {1e300, ""}, {true, ""}, {nil, ""}, {[]any{"a"}, ""},
	} {
		if got := settingText(tt.value); got != tt.want {
			t.Errorf("%#v: %q, want %q", tt.value, got, tt.want)
		}
	}
}

// A value the addon may read itself is not held to the length of one it may not, and a short one
// is not looked for in the answer.
func TestDeliveredSecret(t *testing.T) {
	const answer = "a pin is 1234, and 12345678"
	h := newHost(t, answering(200, "", answer))
	for _, tt := range []struct{ value, want string }{
		{"1234", answer},
		{" 1234  \t  ", answer}, // no longer for the blanks around it
		{"12345678", "a pin is 1234, and ***"},
	} {
		s := ref(tt.value, manifest.Inject{Query: "pin"})
		s.Delivered = true
		got, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}}, vault{"s": s})
		if err != nil || *got.Body != tt.want {
			t.Errorf("%q: %+v, %v", tt.value, got, err)
		}
	}
}
