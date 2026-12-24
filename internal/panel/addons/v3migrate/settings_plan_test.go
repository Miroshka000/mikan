package v3migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
)

// infoV1 is what the adapter id of v1 said of itself (testdata/addons-v3/payments/v1-info).
func infoV1(t *testing.T, id string) addons.Info {
	t.Helper()
	b, err := os.ReadFile("../../../../testdata/addons-v3/payments/v1-info/" + id + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var info addons.Info
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func adapterManifest(t *testing.T, id string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse(v3paytest.Manifest(t, id))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A field that held a key in v1 and is not in the table would go among the settings in the open.
func TestTheSecretsOfTheTableAreThoseOfTheForms(t *testing.T) {
	adapters := 0
	for _, o := range officials {
		if o.ID == "telegram" {
			continue
		}
		adapters++
		var secrets []string
		for _, f := range infoV1(t, o.ID).Settings {
			if f.Secret {
				secrets = append(secrets, f.Key)
			}
		}
		slices.Sort(secrets)
		if want := slices.Sorted(slices.Values(o.Secrets)); !slices.Equal(secrets, want) {
			t.Errorf("%s: the form of v1 has the secrets %q, the table %q", o.ID, secrets, want)
		}
	}
	if adapters != 6 {
		t.Errorf("%d adapters", adapters)
	}
}

// Keys of no provider, in the shapes the panel's own tokens have (credscan/shapes.go).
var (
	cryptoPayToken = "123456:AA" + strings.Repeat("xY7", 11)
	rollyPaySecret = "whsec_" + strings.Repeat("aB3d", 10)
)

func TestPlanSettings(t *testing.T) {
	const shop, key = `"shop_id": "500100"`, `"secret_key": "test_shop-key-of-yookassa"`
	yookassaKey := map[string]string{"secret_key": "test_shop-key-of-yookassa"}
	for name, tc := range map[string]struct {
		id, values string
		enabled    bool
		// form are the values of the form as JSON, secrets those entered, and warnings are of the rest.
		form     string
		secrets  map[string]string
		warnings []Warning
	}{
		"all there": {id: "yookassa", values: shop + `, "receipt_vat_code": "7", ` + key, enabled: true,
			form: `{"receipt_vat_code":"7","shop_id":"500100"}`, secrets: yookassaKey},
		"a key in the shape of a bot's token": {id: "cryptobot", values: `"token": "` + cryptoPayToken + `"`, enabled: true,
			form: `{}`, secrets: map[string]string{"token": cryptoPayToken}},
		"a key in the shape of a webhook's secret": {id: "rollypay", values: `"api_key": "api-key-of-rollypay", "signing_secret": "` + rollyPaySecret + `", "test": true`,
			form: `{"test":true}`, secrets: map[string]string{"api_key": "api-key-of-rollypay", "signing_secret": rollyPaySecret}},
		"a value in the shape of a bot's token": {id: "yookassa", values: shop + `, ` + key + `, "note": "` + cryptoPayToken + `"`,
			form: `{"shop_id":"500100"}`, secrets: yookassaKey, warnings: []Warning{{WarnSettingNotMoved, "note", reasonCredential}}},
		"a field v3 has not": {id: "yookassa", values: shop + `, ` + key + `, "color": "red"`,
			form: `{"shop_id":"500100"}`, secrets: yookassaKey, warnings: []Warning{{WarnSettingNotMoved, "color", manifest.ProblemUnknown}}},
		"a value v3 does not take, of a required field": {id: "yookassa", values: `"shop_id": "five", ` + key, enabled: true,
			form: `{}`, secrets: yookassaKey, warnings: []Warning{{WarnSettingNotMoved, "shop_id", manifest.ProblemPattern}}},
		"a value of another type": {id: "cryptobot", values: `"token": 12345678, "testnet": "yes"`,
			form: `{}`, warnings: []Warning{{WarnSecretNotMoved, "token", manifest.ProblemType}, {WarnSettingNotMoved, "testnet", manifest.ProblemType}}},
		"a key shorter than v3 takes": {id: "yookassa", values: shop + `, "secret_key": "short"`, enabled: true,
			form: `{"shop_id":"500100"}`, warnings: []Warning{{WarnSecretNotMoved, "secret_key", manifest.ProblemTooShort}}},
		"empty fields and spaces": {id: "yookassa", values: `"shop_id": " 500100 ", "secret_key": "  ", "receipt_vat_code": null`,
			form: `{"shop_id":"500100"}`, warnings: []Warning{{WarnSecretNotMoved, "secret_key", manifest.ProblemRequired}}},
		"half filled in": {id: "platega", values: ``,
			form: `{}`, warnings: []Warning{{WarnSettingNotMoved, "merchant_id", manifest.ProblemRequired}, {WarnSecretNotMoved, "secret", manifest.ProblemRequired}}},
	} {
		was, ok := readSettingsV1(fmt.Sprintf(`{"enabled": %t, "values": {%s}}`, tc.enabled, tc.values))
		if !ok {
			t.Fatalf("%s: not read", name)
		}
		adapter, _ := officialAdapter(tc.id)
		plan, err := planSettings(was, adapterManifest(t, tc.id), adapter.Secrets, credscan.PanelSecrets{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		form, err := json.Marshal(plan.values)
		if err != nil || string(form) != tc.form || plan.enabled != tc.enabled {
			t.Errorf("%s: the form has %s, on %t; want %s", name, form, plan.enabled, tc.form)
		}
		entered := map[string]*string{}
		for secret, value := range maps.All(tc.secrets) {
			entered[secret] = &value
		}
		if !reflect.DeepEqual(plan.secrets, v3secrets.ChangesOf(entered)) {
			t.Errorf("%s: other secrets than %d of the case", name, len(entered))
		}
		if !slices.Equal(plan.warnings, tc.warnings) {
			t.Errorf("%s: warnings %+v, want %+v", name, plan.warnings, tc.warnings)
		}
	}
}

// What only the admin gives in the form does not come from v1, and neither does a text the database keeps
// in no document.
func TestPlanLeavesWhatTheFormAsksTheAdminFor(t *testing.T) {
	m := adapterManifest(t, "yookassa")
	m.Settings = &manifest.Settings{Properties: map[string]*manifest.Field{
		"mirror": {Type: "string", Format: manifest.FormatHost, Egress: true},
		"note":   {Type: "string"},
	}}
	was, _ := readSettingsV1(`{"values": {"mirror": "pay.example.com", "note": "a\u0000b", "secret_key": "test_shop-key-of-yookassa"}}`)
	plan, err := planSettings(was, m, []string{"secret_key"}, credscan.PanelSecrets{})
	want := []Warning{{WarnSettingNotMoved, "mirror", reasonInForm}, {WarnSettingNotMoved, "note", "characters"}}
	if err != nil || len(plan.values) != 0 || !slices.Equal(plan.warnings, want) {
		t.Errorf("%v: values %v, warnings %+v, want %+v", err, plan.values, plan.warnings, want)
	}
}

// A manifest that forgot a key of v1 refuses the move only when there is a key to lose.
func TestPlanRefusesASecretTheManifestForgot(t *testing.T) {
	m := adapterManifest(t, "rollypay")
	delete(m.Secrets, "signing_secret")
	secrets := []string{"api_key", "signing_secret"}
	was, _ := readSettingsV1(`{"enabled": true, "values": {"api_key": "api-key-of-rollypay", "signing_secret": "` + rollyPaySecret + `"}}`)
	_, err := planSettings(was, m, secrets, credscan.PanelSecrets{})
	var forgot *SecretNotDeclaredError
	var refused *spec.InstallError
	if !errors.As(err, &forgot) || forgot.Name != "signing_secret" || !errors.As(err, &refused) || refused.Value != "/secrets/signing_secret" {
		t.Errorf("the key would go in the open: %v", err)
	}
	was, _ = readSettingsV1(`{"values": {"api_key": "api-key-of-rollypay"}}`)
	if _, err := planSettings(was, m, secrets, credscan.PanelSecrets{}); err != nil {
		t.Errorf("no key to lose: %v", err)
	}
}
