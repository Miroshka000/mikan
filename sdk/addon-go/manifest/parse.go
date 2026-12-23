package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const pointerContributes = "/contributes"

// Parse reads a manifest, the bytes of mikan.addon.json as they are, and checks all of it that
// depends neither on the tier nor on the panel's settings (§3.4, §14.2), in this order:
//
//  1. the file: at most MaxBytes of strict JSON (addontrust.DecodeStrict);
//  2. manifest is 3;
//  3. engines.addon-api is a range the contract allows, and the addon API of this package is
//     in it;
//  4. contributes has no key this package does not know, but for optional ones;
//  5. the rest of the schema, then what the schema cannot say: ref lies in the publisher's
//     namespace, no id repeats in its list, a slot names a page there is, the form is sound
//     (Settings.ValidateSchema), and a secret takes its values from fields the form has.
//
// So a manifest that needs a newer panel is refused as that, not for the fields only the newer
// panel knows. A refusal is an *Error, the first in one order for one file.
//
// Parse does not verify the signature, and a manifest it takes may still be refused for its
// tier, its scopes, its phase or the host.
func Parse(b []byte) (*Manifest, error) {
	var tree any
	if err := addontrust.DecodeStrict(b, MaxBytes, &tree); err != nil {
		return nil, refuseSyntax(err)
	}
	doc, ok := tree.(map[string]any)
	if !ok {
		return nil, invalid("", "want an object")
	}
	if e := checkVersions(doc); e != nil {
		return nil, e
	}
	unsupported, e := takeUnsupported(doc)
	if e != nil {
		return nil, e
	}
	if e := checkSchema(doc); e != nil {
		return nil, e
	}
	m, err := decode(b, doc)
	if err != nil {
		return nil, err
	}
	m.Contributes.Paths = contributionsOf(doc)
	m.Contributes.Unsupported = unsupported
	m.fillDefaults()
	if e := m.checkRules(); e != nil {
		return nil, e
	}
	return m, nil
}

// checkVersions reads what says whether the rest is for this package at all, and nothing
// around it: a manifest of a newer minor may have fields next to it that are unknown here.
func checkVersions(doc map[string]any) *Error {
	if e := checkField(schema, doc, "", "manifest"); e != nil {
		return e
	}
	engines, ok := doc["engines"].(map[string]any)
	if !ok {
		return invalid("/engines", "want an object with addon-api")
	}
	if e := checkField(schema.fields["engines"], engines, "/engines", "addon-api"); e != nil {
		return e
	}
	text, _ := engines["addon-api"].(string)
	minor, err := oldestMinor(text)
	if err != nil {
		return invalid(pointerAddonAPI, err.Error())
	}
	if minor > apiMinor {
		return outdated(pointerAddonAPI, "addon-api "+apiVersion(minor),
			fmt.Sprintf("needs the addon API %s, this is %s", apiVersion(minor), apiVersion(apiMinor)))
	}
	return nil
}

// checkField checks one required field of an object by the object's rule.
func checkField(object *rule, obj map[string]any, at, name string) *Error {
	value, ok := obj[name]
	if !ok {
		return invalid(join(at, name), "the field is required")
	}
	if f := object.fields[name].check(value, join(at, name)); f != nil {
		return invalid(f.at, f.reason)
	}
	return nil
}

// takeUnsupported takes the keys of contributes the schema does not have out of doc and
// returns them. Each is a contribution of a newer panel, so it has a name as contributions do,
// and says itself that the addon does without it.
func takeUnsupported(doc map[string]any) ([]string, *Error) {
	contributes, ok := doc["contributes"].(map[string]any)
	if !ok {
		return nil, nil // none, or not an object, which the schema refuses
	}
	var unsupported []string
	for _, key := range slices.Sorted(maps.Keys(contributes)) {
		if _, known := defs["contributes"].fields[key]; known {
			continue
		}
		at := join(pointerContributes, key)
		if f := defs["identifier"].check(key, at); f != nil {
			return nil, invalid(at, "no contribution has such a name: "+f.reason)
		}
		contribution, _ := contributes[key].(map[string]any)
		if contribution["optional"] != true {
			return nil, outdated(at, "contributes."+key, "an unknown contribution that is not optional")
		}
		unsupported = append(unsupported, key)
		delete(contributes, key)
	}
	return unsupported, nil
}

// checkSchema holds doc to the schema. A manifest without publisher is an unsigned one, so
// outside of local/ it is refused as a signature is (errors.yaml, manifest_signature).
func checkSchema(doc map[string]any) *Error {
	f := schema.check(doc, "")
	if f == nil {
		return nil
	}
	if _, signed := doc["publisher"]; !signed && f.at == "/publisher" {
		return &Error{Code: CodeSignature, Pointer: f.at,
			Reason: "a manifest without publisher is unsigned, and only local/<name> goes unsigned"}
	}
	return invalid(f.at, f.reason)
}

// decode reads doc, which the schema has passed, into a Manifest. It is doc written out again
// that encoding/json reads, not the file: every field of it is one the schema knows, by its
// exact name and once, and exactNumbers settles its numbers, so there is nothing two readers
// could read apart. An error here is a type of this package that drifted from the schema, no
// fault of the manifest.
func decode(b []byte, doc map[string]any) (*Manifest, error) {
	checked, err := json.Marshal(exactNumbers(doc))
	if err != nil {
		return nil, fmt.Errorf("manifest: write the checked manifest: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(checked))
	dec.UseNumber()
	m := new(Manifest)
	if err := dec.Decode(m); err != nil {
		return nil, fmt.Errorf("manifest: read the checked manifest: %w", err)
	}
	if m.Settings == nil {
		return m, nil
	}
	var fields map[string]json.RawMessage
	if err := addontrust.DecodeStrict(b, MaxBytes, &fields); err != nil {
		return nil, refuseSyntax(err)
	}
	m.Settings.Raw = fields["settings"]
	return m, nil
}

// contributionsOf are the paths of the contributions doc makes. One it switches off, false or
// an empty list, it does not make.
func contributionsOf(doc map[string]any) []string {
	contributes, _ := doc["contributes"].(map[string]any)
	var paths []string
	for _, path := range contributionPaths {
		key, part, isPart := strings.Cut(path, ".")
		value, made := contributes[key]
		if isPart {
			parts, _ := value.(map[string]any)
			value, made = parts[part]
		}
		list, isList := value.([]any)
		if made && value != false && !(isList && len(list) == 0) {
			paths = append(paths, path)
		}
	}
	return paths
}

// fillDefaults writes out what the schema says a field left out means.
func (m *Manifest) fillDefaults() {
	if m.Contacts.WindowDays == 0 {
		m.Contacts.WindowDays = defaultWindowDays
	}
	if m.Runtime.Type == RuntimeContainer {
		if m.Runtime.MemMB == 0 {
			m.Runtime.MemMB = defaultMemMB
		}
		if m.Runtime.CPUs == 0 {
			m.Runtime.CPUs = defaultCPUs
		}
	}
	for i := range m.Egress {
		if m.Egress[i].Ports == nil {
			m.Egress[i].Ports = slices.Clone(defaultPorts)
		}
	}
	for name, s := range m.Secrets {
		m.Secrets[name] = s.withDefaults()
	}
	if m.Settings == nil {
		return
	}
	for _, f := range m.Settings.All() {
		if f.Egress && f.EgressPorts == nil {
			f.EgressPorts = slices.Clone(defaultPorts)
		}
	}
}

func (s Secret) withDefaults() Secret {
	if s.Delivery == "" {
		s.Delivery = defaultDelivery
	}
	if s.Inject != nil && s.Inject.Header != "" && s.Inject.Format == "" {
		s.Inject.Format = defaultFormat
	}
	return s
}
