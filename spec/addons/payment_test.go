package addonspec

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"
)

const paymentPoint = "payment.provider"

func paymentProvider(t *testing.T, c *Contract) Point {
	t.Helper()
	p, ok := c.Points.Points.Get(paymentPoint)
	if !ok || p.Webhook == nil || p.Verify == nil {
		t.Fatalf("points.yaml has no %s with webhook and verify", paymentPoint)
	}
	return p
}

// The examples of the lane payments show every field points.yaml gives its items and nothing
// else: the panel, the library of the adapters and its stub of the panel read the forms there.
func TestPaymentItemsMatchTheirFields(t *testing.T) {
	c := load(t)
	p := paymentProvider(t, c)
	for _, kind := range slices.Concat(p.BodyFields.Keys, p.ResultFields.Keys) {
		if !slices.Contains(p.Items, kind) {
			t.Errorf("points.yaml has fields of %s, which is no item", kind)
		}
	}
	for _, kind := range p.Items {
		k := c.Inbox.Kinds.Items[kind]
		if k.DeadlineMS == nil || k.DeadlineMS.Default != p.DeadlineS*1000 {
			t.Errorf("%s: deadline %v, want the default of %d s", kind, k.DeadlineMS, p.DeadlineS)
		}
		if k.Note["ru"] == "" || k.Note["en"] == "" {
			t.Errorf("%s: no note", kind)
		}
		own := p.BodyFields.Items[kind]
		if kind == "payment.invoice" {
			own = p.InvoiceFields
		}
		for part, tc := range map[string]struct {
			example yaml.Node
			fields  map[string]ItemField
		}{
			"body":   {k.Body, merged(p.ItemCommonFields.Items, own.Items)},
			"result": {k.Result, p.ResultFields.Items[kind].Items},
		} {
			var v any
			if err := tc.example.Decode(&v); err != nil {
				t.Fatalf("%s %s: %v", kind, part, err)
			}
			for _, m := range objectMismatches(kind+" "+part, v, tc.fields) {
				t.Error(m)
			}
		}
	}
}

func merged(a, b map[string]ItemField) map[string]ItemField {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

// objectMismatches lists where an example differs from the fields it shows.
func objectMismatches(at string, v any, fields map[string]ItemField) []string {
	obj, ok := v.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("%s: %T, want an object", at, v)}
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(obj)) {
		f, known := fields[name]
		if !known {
			out = append(out, at+"."+name+" is not in points.yaml")
			continue
		}
		out = append(out, valueMismatches(at+"."+name, obj[name], f, f.Type)...)
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if _, shown := obj[name]; !shown {
			out = append(out, at+"."+name+" is not in the example")
		}
	}
	return out
}

func valueMismatches(at string, v any, f ItemField, typ string) []string {
	if inner, ok := strings.CutPrefix(typ, "array<"); ok {
		list, isList := v.([]any)
		if !isList || len(list) == 0 {
			return []string{at + ": want a list with items"}
		}
		return valueMismatches(at+"/0", list[0], f, strings.TrimSuffix(inner, ">"))
	}
	if inner, ok := strings.CutPrefix(typ, "map<"); ok {
		var out []string
		object, isObject := v.(map[string]any)
		if !isObject || len(object) == 0 {
			return []string{at + ": want an object with names"}
		}
		for name, value := range object {
			out = append(out, valueMismatches(at+"."+name, value, f, strings.TrimSuffix(inner, ">"))...)
		}
		return out
	}
	if typ == "object" && len(f.Fields.Keys) > 0 {
		return objectMismatches(at, v, f.Fields.Items)
	}
	return scalarMismatches(at, v, f, typ)
}

func scalarMismatches(at string, v any, f ItemField, typ string) []string {
	ok := false
	switch v := v.(type) {
	case string:
		ok = typ == "string" && (len(f.Values) == 0 || slices.Contains(f.Values, v)) &&
			(f.Pattern == "" || regexp.MustCompile(f.Pattern).MatchString(v))
	case int:
		ok = typ == "int64" || typ == "integer"
	case bool:
		ok = typ == "boolean"
	case map[string]any:
		ok = typ == "object"
	}
	if !ok {
		return []string{fmt.Sprintf("%s: %v is no %s of points.yaml", at, v, typ)}
	}
	return nil
}

// mac is the MAC of an internal algorithm, as the providers sign (§16.3).
func (v PaymentVector) mac() (string, error) {
	data := []byte(v.Data)
	if v.DataBase64 != "" {
		var err error
		if data, err = base64.StdEncoding.DecodeString(v.DataBase64); err != nil {
			return "", err
		}
	}
	switch v.Alg {
	case "hmac-sha256-sha256key":
		key := sha256.Sum256([]byte(v.Secret))
		m := hmac.New(sha256.New, key[:])
		m.Write(data)
		return hex.EncodeToString(m.Sum(nil)), nil
	case "md5-colon-secret":
		sum := md5.Sum(append(append(data, ':'), v.Secret...))
		return hex.EncodeToString(sum[:]), nil
	}
	return "", fmt.Errorf("no such algorithm")
}

func TestPaymentVerifyVectors(t *testing.T) {
	v := paymentProvider(t, load(t)).Verify
	if v.PerItemMax != 8 {
		t.Errorf("per_item_max %d", v.PerItemMax)
	}
	covered := map[string]bool{}
	for i, vec := range v.Vectors {
		if got, err := vec.mac(); err != nil || got != vec.MAC {
			t.Errorf("vector %d of %s: %s (%v), want %s", i, vec.Alg, vec.MAC, err, got)
		}
		covered[vec.Alg] = true
	}
	for _, alg := range v.Algs.Keys {
		if text := v.Algs.Items[alg]; !covered[alg] || text["ru"] == "" || text["en"] == "" {
			t.Errorf("%s: no vector or no text", alg)
		}
	}
}

// An algorithm of the payment adapters in egress.yaml would be open to every addon.
func TestLoadRefusesAPublicPaymentAlgorithm(t *testing.T) {
	fsys := copyFS(t)
	text := strings.ReplaceAll(string(fsys["egress.yaml"].Data), "\r\n", "\n")
	changed := strings.Replace(text, "  algs:\n", "  algs:\n    md5-colon-secret: {ru: \"x\", en: \"x\"}\n", 1)
	if changed == text {
		t.Fatal("the edit did not apply")
	}
	fsys["egress.yaml"] = &fstest.MapFile{Data: []byte(changed)}
	if _, err := LoadFS(fsys); err == nil || !strings.Contains(err.Error(), "md5-colon-secret") {
		t.Errorf("loaded: %v", err)
	}
}

// The limits of a notification read as sizes, the panel drops what tells of itself or of a
// session, and each code of an answer has its side, its texts and the form of a code.
func TestPaymentWebhookAndErrors(t *testing.T) {
	c := load(t)
	p := paymentProvider(t, c)
	w := p.Webhook
	if size(t, w.BodyMax) != 64<<10 || size(t, w.Headers.TotalMax) != 16<<10 || w.Headers.NamesMax != 64 || w.RetryAfterS != 30 ||
		w.InHandMax < 1 || w.InHandMax >= c.Inbox.Lanes.Items[p.Lane].InFlight {
		t.Errorf("webhook %+v", w)
	}
	// A forged notification takes a poll, an answer and a check of its signature.
	const requests = 3
	if rps, ok := c.Budgets.Budgets.Items["rps"].Default.(int); !ok || w.PerSecondMax < 1 || w.PerSecondMax*requests >= rps {
		t.Errorf("webhook: per_second_max %d leaves none of the %d requests of a second", w.PerSecondMax, rps)
	}
	if one := w.PerAddress; one.InHandMax < 1 || one.InHandMax >= w.InHandMax || one.PerSecondMax >= w.PerSecondMax ||
		one.RefusedPerSecondMax < 1 || one.RefusedPerSecondMax >= one.PerSecondMax || one.RefusedForS < 1 {
		t.Errorf("webhook: one address leaves none of the places to others, or has none: %+v", one)
	}
	for _, name := range []string{"Cookie", "Authorization", "Forwarded", "X-Real-Ip"} {
		if !slices.Contains(w.Headers.Dropped, name) {
			t.Errorf("webhook headers: %s is not dropped", name)
		}
	}
	if !slices.Equal(w.Headers.DroppedPrefixes, []string{"Proxy-", "X-Forwarded-"}) {
		t.Errorf("webhook headers: dropped_prefixes %v", w.Headers.DroppedPrefixes)
	}
	code := regexp.MustCompile(c.Inbox.Problems.Code)
	for _, name := range p.Errors.Keys {
		e := p.Errors.Items[name]
		if e.By != PaymentErrorByAdapter && e.By != PaymentErrorByPanel || e.Ru == "" || e.En == "" || !code.MatchString(name) {
			t.Errorf("errors.%s: %+v", name, e)
		}
	}
}
