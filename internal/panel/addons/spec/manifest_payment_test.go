package spec

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// paymentSamples holds the manifests of the six payment adapters and what the protocol 1 ones
// answer /v1/info with: the adapters of the marketplace are written to these, and the settings
// of an adapter move to v3 by them.
const paymentSamples = "../../../../testdata/addons-v3/payments"

var paymentAdapters = []string{"cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}

// adapterManifest is the manifest of an adapter as an object to change.
func adapterManifest(t *testing.T, id string) map[string]any {
	t.Helper()
	var doc map[string]any
	readSample(t, "manifests", id, &doc)
	return doc
}

func readSample(t *testing.T, dir, id string, out any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(paymentSamples, dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s/%s: %v", dir, id, err)
	}
}

func parseDoc(t *testing.T, doc map[string]any) *manifest.Manifest {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return m
}

func checkDoc(t *testing.T, doc map[string]any, way string) (Checked, string) {
	t.Helper()
	got, e := CheckManifest(parseDoc(t, doc), installs[way].env())
	return got, verdict(e)
}

// at is the object of doc under keys.
func at(t *testing.T, doc map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, k := range keys {
		next, ok := doc[k].(map[string]any)
		if !ok {
			t.Fatalf("no object %s", strings.Join(keys, "/"))
		}
		doc = next
	}
	return doc
}

// renamed is the manifest under the name of another publisher, as one who copies an adapter
// into the registry, a source or a local folder would have it.
func renamed(t *testing.T, doc map[string]any, ns string) map[string]any {
	t.Helper()
	doc["ref"] = ns + "/pay"
	at(t, doc, "runtime")["image"] = "ghcr.io/" + ns + "/pay"
	if ns == "local" {
		delete(doc, "publisher")
	} else {
		at(t, doc, "publisher")["ns"] = ns
	}
	return doc
}

// The six manifests pass as official ones and hold nothing beside the payment method and their
// hosts; under any other tier the point is closed, whatever name the manifest has (§8.14).
func TestPaymentAdapterManifests(t *testing.T) {
	for _, id := range paymentAdapters {
		got, e := checkDoc(t, adapterManifest(t, id), "official")
		if e != "" {
			t.Errorf("%s: %s", id, e)
			continue
		}
		g := got.Grant
		if !slices.Equal(g.Contributes, []string{"payment"}) || len(g.Permissions) > 0 || len(g.Egress) > 0 || len(g.Inactive) > 0 {
			t.Errorf("%s: contributes %v, permissions %v, egress %v, inactive %v", id, g.Contributes, g.Permissions, g.Egress, g.Inactive)
		}
		for _, s := range g.Secrets {
			if s.Delivery == DeliveryValue || len(s.Hosts) > 0 && !slices.Equal(s.Hosts, g.Payment.API) {
				t.Errorf("%s: secret %+v, want it by reference to %v", id, s, g.Payment.API)
			}
		}
		if n := InstallBudgets(g, TierOfficial)[budgetEgress]; n != 10240 {
			t.Errorf("%s: %d MiB of egress a day", id, n)
		}
		for way, ns := range map[string]string{"verified": "acme", "community": "acme", "local": "local", "local, dev": "local"} {
			if _, e := checkDoc(t, renamed(t, adapterManifest(t, id), ns), way); e != "tier_denied contributes.payment" {
				t.Errorf("%s as %s: %q", id, way, e)
			}
			if _, e := checkDoc(t, adapterManifest(t, id), way); e == "" {
				t.Errorf("%s with the panel's own namespace passes as %s", id, way)
			}
		}
	}
}

// What of an adapter's manifest the check holds to api_hosts.
func TestPaymentAdapterHosts(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		change   func(doc map[string]any)
		want     string
	}{
		{"a secret beside api_hosts", "yookassa", func(doc map[string]any) {
			at(t, doc, "secrets", "secret_key")["hosts"] = []any{"yoomoney.ru"}
		}, "manifest_invalid /secrets/secret_key/hosts/0"},
		{"a bot as the API", "cryptobot", func(doc map[string]any) {
			at(t, doc, "contributes", "payment")["api_hosts"] = []any{"pay.crypt.bot", "testnet-pay.crypt.bot", "t.me"}
		}, "manifest_invalid /contributes/payment/api_hosts/2"},
	} {
		doc := adapterManifest(t, tc.id)
		tc.change(doc)
		if _, e := checkDoc(t, doc, "official"); e != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, e, tc.want)
		}
	}
}

// v1Setting is a field of the form of a protocol 1 adapter.
type v1Setting struct {
	Key, Type, Pattern string
	Secret, Required   bool
}

// The form of v3 takes every value the form of protocol 1 took, under the same key and of the same
// JSON type, and the secrets have their keys: an adapter's settings move to v3 as they are.
func TestPaymentSettingsTakeWhatProtocol1Took(t *testing.T) {
	for _, id := range paymentAdapters {
		var info struct{ Settings []v1Setting }
		readSample(t, "v1-info", id, &info)
		m := parseDoc(t, adapterManifest(t, id))
		var secrets, fields, required []string
		for _, s := range info.Settings {
			if s.Secret {
				secrets = append(secrets, s.Key)
				continue
			}
			fields = append(fields, s.Key)
			if s.Required {
				required = append(required, s.Key)
			}
			if f := m.Settings.Properties[s.Key]; f != nil {
				checkV1Values(t, id, s, f, m.Settings)
			}
		}
		slices.Sort(secrets)
		slices.Sort(fields)
		if got := slices.Sorted(maps.Keys(m.Secrets)); !slices.Equal(got, secrets) {
			t.Errorf("%s: secrets %v, protocol 1 had %v", id, got, secrets)
		}
		if got := slices.Sorted(maps.Keys(m.Settings.Properties)); !slices.Equal(got, fields) || !slices.Equal(m.Settings.Required, required) {
			t.Errorf("%s: fields %v, required %v; protocol 1 had %v and %v", id, got, m.Settings.Required, fields, required)
		}
	}
}

// v1Samples are values of the fields that are no choice, the longest the pattern lets through
// among them; the panel of protocol 1 bounded a value of any pattern to 4096 characters.
var v1Samples = map[string][]any{
	"cardlink/shop_id":    {"a", strings.Repeat("Z_-9", 16)},
	"platega/merchant_id": {"5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b", "5B0C6F0E-2D4A-4F7E-9C3B-8A1D2E3F4A5B"},
	"tribute/products":    {"7", "17 , 18,19", "1" + strings.Repeat(",1", 2047)},
	"yookassa/shop_id":    {"1", strings.Repeat("9", 20)},
}

// words are the literals of a pattern such as ^(BANK_CARD|SBP)?$.
var words = regexp.MustCompile(`[A-Za-z_]+`)

func checkV1Values(t *testing.T, id string, s v1Setting, f *manifest.Field, form *manifest.Settings) {
	t.Helper()
	name := id + "/" + s.Key
	values := []any{true, false}
	if s.Type == "string" {
		pattern := regexp.MustCompile(s.Pattern)
		values = v1Samples[name]
		if len(f.Enum) > 0 {
			for _, word := range words.FindAllString(s.Pattern, -1) {
				values = append(values, word)
			}
			for n := range 100 {
				values = append(values, strconv.Itoa(n))
			}
		} else if f.Pattern != s.Pattern {
			t.Errorf("%s: pattern %s, protocol 1 had %s", name, f.Pattern, s.Pattern)
		}
		values = slices.DeleteFunc(slices.Clone(values), func(v any) bool { return !pattern.MatchString(v.(string)) })
	}
	if len(values) < 2 {
		t.Errorf("%s: %d values to try", name, len(values))
	}
	for _, v := range values {
		for _, p := range form.ValidateValues(map[string]any{s.Key: v}) {
			if p.Field == s.Key {
				t.Errorf("%s: %v is refused: %s", name, v, p.Code)
			}
		}
	}
}
