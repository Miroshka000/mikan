package v3migrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3settings"
)

// Warning is what the admin has to hear of an addon that was moved. It never has a value of his.
type Warning struct {
	Code string `json:"code"`
	// Field is the setting or the secret it is about, "" for the settings as a whole.
	Field string `json:"field,omitempty"`
	// Reason is why, a code of what is wrong with a value of a form (manifest.Problem,
	// v3secrets.Problem) or one of the reasons below.
	Reason string `json:"reason,omitempty"`
}

// The codes of the warnings of the settings.
const (
	WarnSettingsUnreadable = "settings_unreadable" // they are no JSON: the adapter is off, and what is saved stays as it is
	WarnSettingNotMoved    = "setting_not_moved"   // the form of v3 is without the field
	WarnSecretNotMoved     = "secret_not_moved"    // the admin enters the key again
)

// The reasons a value did not go over that no form gives.
const (
	reasonCredential = "credential" // it is, or may be, a credential no addon gets (credscan)
	reasonInForm     = "in_form"    // it opens a host or names an object, which only the admin does, in the form
)

// SecretNotDeclaredError refuses a move: the manifest does not declare a secret of v1 that has a value,
// so it would go among the settings, which the addon and the admin's API read.
type SecretNotDeclaredError struct{ Name string }

func (e *SecretNotDeclaredError) Error() string {
	return fmt.Sprintf("v3migrate: the manifest declares no secret %q, which the adapter of v1 had", e.Name)
}

// Unwrap is the refusal of the manifest, for the admin who installs the adapter himself.
func (e *SecretNotDeclaredError) Unwrap() error {
	return &spec.InstallError{Code: manifest.CodeInvalid, Value: "/secrets/" + e.Name, Reason: "the adapter before it kept this secret"}
}

// settingsV1 is what the panel kept for an adapter of v1 (billing.AddonConfig).
type settingsV1 struct {
	Enabled bool           `json:"enabled"`
	Values  map[string]any `json:"values"`
}

// readSettingsV1 reads the setting raw, less the fields without a value; false: it is not what the panel
// wrote. It does not say why: encoding/json quotes the text it stops at.
func readSettingsV1(raw string) (settingsV1, bool) {
	var was settingsV1
	if !json.Valid([]byte(raw)) { // a Decoder leaves what comes after the value unread
		return was, false
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&was); err != nil {
		return settingsV1{}, false
	}
	for name, v := range was.Values {
		if text, ok := v.(string); ok {
			v = strings.TrimSpace(text) // as the form of either protocol reads it
			was.Values[name] = v
		}
		if v == nil || v == "" {
			delete(was.Values, name)
		}
	}
	return was, true
}

// texts are the values as planSettings scans them.
func (s settingsV1) texts() []any {
	texts := make([]any, 0, len(s.Values))
	for _, v := range s.Values {
		texts = append(texts, textOf(v))
	}
	return texts
}

func textOf(v any) []byte {
	if text, ok := v.(string); ok {
		return []byte(text)
	}
	var b bytes.Buffer
	_ = json.NewEncoder(&b).Encode(v) // it was decoded from JSON
	return b.Bytes()
}

// settingsPlan is where the settings of an adapter of v1 go.
type settingsPlan struct {
	enabled bool
	values  map[string]any
	secrets v3secrets.Changes
	// found are the credentials of the panel's among them.
	found    []credscan.Removed
	warnings []Warning
}

// planSettings sorts was into the form and the secrets of m, by the rules the admin's own save is held to
// (v3settings.Propose), field by field: what does not fit is left out with a Warning and holds no other
// up. v1Secrets are the fields of v1 that hold a secret, and panel the panel's own, loaded for was.texts.
func planSettings(was settingsV1, m *manifest.Manifest, v1Secrets []string, panel credscan.PanelSecrets) (settingsPlan, error) {
	p := settingsPlan{enabled: was.Enabled, values: map[string]any{}}
	declared, entered := spec.UsableSecrets(m), map[string]*string{}
	for _, name := range slices.Sorted(maps.Keys(was.Values)) {
		v := was.Values[name]
		if _, secret := declared[name]; secret {
			// The provider's own key may have the shape of someone's token.
			if text, ok := v.(string); !ok {
				p.leave(WarnSecretNotMoved, name, manifest.ProblemType)
			} else if !p.holdsCredential(WarnSecretNotMoved, name, v, panel.LiveOnly()) {
				entered[name] = &text
			}
			continue
		}
		if slices.Contains(v1Secrets, name) {
			return settingsPlan{}, &SecretNotDeclaredError{Name: name}
		}
		if !p.holdsCredential(WarnSettingNotMoved, name, v, panel) {
			p.values[name] = v
		}
	}
	p.fitValues(m.Settings)
	p.fitSecrets(m, entered)
	p.tellMissing(m.Settings, slices.Sorted(maps.Keys(declared)), entered)
	return p, nil
}

func (p *settingsPlan) leave(code, field, reason string) {
	p.warnings = append(p.warnings, Warning{Code: code, Field: field, Reason: reason})
}

// holdsCredential leaves out a value that holds a credential no addon gets.
func (p *settingsPlan) holdsCredential(code, field string, v any, panel credscan.PanelSecrets) bool {
	_, removed := credscan.Redact(textOf(v), panel)
	if removed == nil {
		return false
	}
	p.leave(code, field, reasonCredential)
	p.found = append(p.found, removed...)
	return true
}

// fitValues leaves out the values form does not take.
func (p *settingsPlan) fitValues(form *manifest.Settings) {
	for _, name := range slices.Sorted(maps.Keys(p.values)) {
		if reason := unfit(form, name, p.values[name]); reason != "" {
			delete(p.values, name)
			p.leave(WarnSettingNotMoved, name, reason)
		}
	}
}

// unfit is why the field name of form does not take v, "" when it does.
func unfit(form *manifest.Settings, name string, v any) string {
	checked := form.Check(map[string]any{name: v})
	// The rest are of the required fields that are not there. One of the form as a whole is about v.
	i := slices.IndexFunc(checked.Problems, func(p manifest.Problem) bool { return p.Field == name || p.Field == "" })
	text, _ := v.(string)
	switch {
	case i >= 0:
		return checked.Problems[i].Code
	case len(checked.Hosts)+len(checked.Refs) > 0:
		return reasonInForm
	case strings.ContainsRune(text, 0):
		return v3settings.ProblemCharacters
	}
	return ""
}

// fitSecrets keeps those of entered that m takes beside the values.
func (p *settingsPlan) fitSecrets(m *manifest.Manifest, entered map[string]*string) {
	for _, problem := range v3secrets.ChangesOf(entered).Problems([]*manifest.Manifest{m}, p.values) {
		delete(entered, problem.Name)
		p.leave(WarnSecretNotMoved, problem.Name, problem.Code)
	}
	p.secrets = v3secrets.ChangesOf(entered)
}

// tellMissing warns of what the method does not work without and v1 had no value of.
func (p *settingsPlan) tellMissing(form *manifest.Settings, secrets []string, entered map[string]*string) {
	told := func(name string) bool {
		return slices.ContainsFunc(p.warnings, func(w Warning) bool { return w.Field == name })
	}
	if form != nil {
		for _, name := range slices.Sorted(slices.Values(form.Required)) {
			if _, ok := p.values[name]; !ok && !told(name) {
				p.leave(WarnSettingNotMoved, name, manifest.ProblemRequired)
			}
		}
	}
	for _, name := range secrets {
		if entered[name] == nil && !told(name) {
			p.leave(WarnSecretNotMoved, name, manifest.ProblemRequired)
		}
	}
}
