package v3auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
)

// schemaKeyPrefix is how fields.yaml names an OpenAPI schema: its fields go by JSON name.
const schemaKeyPrefix = "openapi."

// jsonContentType is the only answer a projection reads; images and text carry no fields.
const jsonContentType = "application/json"

// ErrUnclassedAnswer: the answer's schema leads to no named schema of the OpenAPI document,
// so no field of it has a class and nothing of it may reach an addon.
var ErrUnclassedAnswer = errors.New("v3auth: the answer has no named schema to project by")

// errScopeNotGranted: the projection was asked for a scope the grant lacks, which Decide
// should have refused before the operation ran.
var errScopeNotGranted = errors.New("v3auth: the scope is not in the grant")

// neverOpen are the classes no grant opens to any addon (§9.1).
var neverOpen = []spec.FieldClass{spec.FieldAdmin, spec.FieldSecret}

// ipFields are the fields of class pii that hold IP addresses, a string or a list of strings,
// by the keys of fields.yaml. pii opens an address only as its network (§9.1, §9.4): the
// whole one is for wholeIPScope, whose consent names online IPs.
var ipFields = map[string][]string{
	"openapi.AppReportItem":    {"ip"},
	"openapi.AppReportView":    {"ip"},
	"openapi.BoundDeviceView":  {"last_ip"},
	"openapi.DeviceView":       {"ip"},
	"openapi.NodeClientOnline": {"online_ips"},
	"openapi.ReissueResult":    {"online_ips"},
	"openapi.SubLogItem":       {"ip"},
	"openapi.TorrentHitView":   {"ip"},
	"openapi.UserOnlineView":   {"online_ips"},
	"openapi.UserView":         {"online_ips"},
}

// deviceFields are the fields with a device's HWID, by the keys of fields.yaml. The handler puts the
// installation's handle of the device there (DeviceHandle); anything else in them does not go out,
// so a handler that forgets it leaks no HWID (§9.4).
var deviceFields = map[string][]string{
	"openapi.BoundDeviceView": {"hwid"},
	"openapi.DeviceBanView":   {"hwid"},
}

// fieldValues are the fields with the values of the admin's own fields of a subscription, by the keys
// of fields.yaml. The handler puts there those of the subscriptions and the classes the grant's
// users.fields:read opens; an answer that does not show them (ShowsFieldValues) has {} instead, so a
// handler that forgets it leaks no value and an answer kept for a key holds none.
var fieldValues = map[string][]string{
	"openapi.ReissueResult": {"custom_fields"},
	"openapi.UserView":      {"custom_fields"},
}

// The scopes of the admin's own fields. Their pii is that of the fields whose class the admin set to it
// (custom_fields.class): it opens no pii of an answer.
const (
	fieldsReadScope  = "users.fields:read"
	fieldsWriteScope = "users.fields:write"
)

// fieldValuesScope is the scope whose answers show the values of the admin's own fields.
const fieldValuesScope = "users:read"

// ShowsFieldValues: an answer to p under scope has the values of the admin's own fields that
// users.fields:read opens.
func ShowsFieldValues(p Principal, scope string) bool {
	_, granted := p.Grant[fieldsReadScope]
	return granted && scope == fieldValuesScope
}

// wholeIPScope is the scope whose answers keep IP addresses whole.
const wholeIPScope = "traffic.detail:read"

// The leading bits of an address an addon sees outside wholeIPScope (§9.4).
const (
	ipv4NetworkBits = 24
	ipv6NetworkBits = 48
)

// Projector cuts an answer to an addon down to the field classes its grant opens (§6.4,
// §9.1): public under any scope, the scope's base class, the optional classes the grant asked
// for (pii with fields: [pii]; credential only as the base of users.link:read and the like);
// admin and secret never. A field without a class in fields.yaml (spec.FieldClasses) is
// dropped, so a field added later stays closed until someone classes it. A field's class
// bounds the whole value: an object or a list under it is projected again by its own schema.
// An IP address (ipFields) goes as its network, /24 or /48, under every scope but
// traffic.detail:read, a device's HWID only as the installation's handle (deviceFields), and the
// admin's own fields only in the reads of users:read (fieldValues). What is
// cut already stays as it is when it is projected again (a kept answer, §6.7), so a class or a form
// added later must hold to that. It runs on the JSON the operation wrote, by the OpenAPI schema of
// that answer, for an addon's request only: the admin's session, mk_ keys and support get the
// answer as it is. A schema of spec.FieldParts opens by the classes of its own scope besides
// (PartClasses).
type Projector struct {
	registry huma.Registry
}

// NewProjector projects by the schemas of the API's OpenAPI document
// (api.OpenAPI().Components.Schemas), whose names are the openapi.* keys of fields.yaml.
func NewProjector(registry huma.Registry) *Projector {
	return &Projector{registry: registry}
}

// ResponseSchema is the JSON schema of op's answer with status; nil when the operation
// documents none, or only a body that is not JSON (an image, a file).
func ResponseSchema(op *huma.Operation, status int) *huma.Schema {
	resp, ok := op.Responses[strconv.Itoa(status)]
	if !ok || resp == nil {
		return nil
	}
	media, ok := resp.Content[jsonContentType]
	if !ok || media == nil {
		return nil
	}
	return media.Schema
}

// Project is body with only the fields p may see under scope, the scope the operation's mark
// names; schema is the answer's (ResponseSchema). An empty body stays empty. An answer whose
// schema names no schema of the document is ErrUnclassedAnswer: it has no field with a class.
// personal is how many objects of it have personal data (IsPersonal) among what is left: a
// subscription with the names of its devices is one.
func (pr *Projector) Project(p Principal, scope string, schema *huma.Schema, body []byte) (out []byte, personal int, err error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return body, 0, nil
	}
	if !NamesSchema(schema) {
		return nil, 0, ErrUnclassedAnswer
	}
	open, err := OpenClasses(p, scope)
	if err != nil {
		return nil, 0, err
	}
	parts, err := PartClasses(p)
	if err != nil {
		return nil, 0, err
	}
	out, err = projection{registry: pr.registry, open: open, parts: parts, cutIPs: scope != wholeIPScope, fieldValues: ShowsFieldValues(p, scope), personal: &personal}.value(body, schema)
	if err != nil {
		return nil, 0, fmt.Errorf("v3auth: projection of the answer under %s: %w", scope, err)
	}
	return out, personal, nil
}

// IsPersonal: a field of the class tells of a person or opens a subscription, so an addon that gets
// it has read personal data (§6.9).
func IsPersonal(class spec.FieldClass) bool {
	return class == spec.FieldPii || class == spec.FieldCredential
}

// NamesSchema: an answer's schema leads to a named schema of the document, directly, as the
// items of a list or as the values of a map. Only such an answer reaches an addon (Project):
// its scope reads what it holds.
func NamesSchema(s *huma.Schema) bool {
	for s != nil {
		if s.Ref != "" {
			return true
		}
		if s.Items != nil {
			s = s.Items
			continue
		}
		s = mapValues(s)
	}
	return false
}

// OpenClasses are the field classes p sees under scope, in an answer and in an event alike.
func OpenClasses(p Principal, scope string) ([]spec.FieldClass, error) {
	sc, ok := spec.Scopes[scope]
	if !ok {
		return nil, fmt.Errorf("v3auth: scope %q is not in the catalogue", scope)
	}
	perm, ok := p.Grant[scope]
	if !ok {
		return nil, fmt.Errorf("%w: %s", errScopeNotGranted, scope)
	}
	open := []spec.FieldClass{spec.FieldPublic, sc.BaseFields}
	if scope == fieldsReadScope || scope == fieldsWriteScope {
		return open, nil
	}
	for _, asked := range perm.Fields {
		// A class the scope does not offer is not opened even if the grant names it: the
		// grant is checked at consent, the catalogue is what the field classes mean.
		if c := spec.FieldClass(asked); slices.Contains(sc.OptionalFields, c) {
			open = append(open, c)
		}
	}
	return slices.DeleteFunc(open, func(c spec.FieldClass) bool { return slices.Contains(neverOpen, c) }), nil
}

// partSelectors are the selectors under which a permission covers the interlocutor's account, in
// whose answers alone the schemas of spec.FieldParts stand.
var partSelectors = []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorAll}

// checkedParts are the schemas of spec.FieldParts outside the answers of an account. Their operation
// has the object at hand and asks itself whether the part's permission covers it, leaving the
// part's fields empty when it does not, so a permission of any objects opens the schema.
var checkedParts = []string{"openapi.AppReportView"}

// PartClasses are the classes p sees in the schemas of spec.FieldParts, by their keys, besides the
// ones open under the scope of the answer (§16.3): those of the part's own scope, when the grant
// has it for the interlocutor. A permission of other objects alone (own, contacts, segment) opens
// nothing here: whether it covers this very subscription is known to the operations of that scope,
// and to those of checkedParts.
func PartClasses(p Principal) (map[string][]spec.FieldClass, error) {
	out := map[string][]spec.FieldClass{}
	for schema, scope := range spec.FieldParts {
		checked := slices.Contains(checkedParts, schema)
		covers := func(s addonauth.Selector) bool { return checked || slices.Contains(partSelectors, s) }
		if !slices.ContainsFunc(p.Grant[scope].Objects, covers) {
			continue
		}
		open, err := OpenClasses(p, scope)
		if err != nil {
			return nil, err
		}
		out[schema] = open
	}
	return out, nil
}

// schemaName is the name of a schema of the document from its $ref.
func schemaName(ref string) string {
	return ref[strings.LastIndexByte(ref, '/')+1:]
}

// mapValues is the schema of a map's values; nil when s is no map with a value schema.
func mapValues(s *huma.Schema) *huma.Schema {
	values, _ := s.AdditionalProperties.(*huma.Schema)
	return values
}

// projection is one answer's walk: the classes open to the addon over the document's schemas,
// those open besides in a schema of parts alone and whether its IP addresses go as their networks.
type projection struct {
	registry huma.Registry
	open     []spec.FieldClass
	parts    map[string][]spec.FieldClass
	cutIPs   bool
	// fieldValues: the answer shows the values of the admin's own fields.
	fieldValues bool
	// personal counts the objects with personal data among what is kept.
	personal *int
}

// value projects raw by schema s: a named schema by its classes, a list or a map element by
// element. Anything else (a number, a string, a free-form object) is kept whole: the class of
// the field it sits in has already let it through.
func (pj projection) value(raw json.RawMessage, s *huma.Schema) (json.RawMessage, error) {
	if s == nil || isNull(raw) {
		return raw, nil
	}
	switch {
	case s.Ref != "":
		return pj.object(raw, s.Ref)
	case s.Items != nil:
		return pj.list(raw, s.Items)
	case mapValues(s) != nil:
		return pj.mapOf(raw, mapValues(s))
	case len(s.Properties) > 0:
		// An inline object has no name in fields.yaml, so none of its fields has a class.
		return json.RawMessage("{}"), nil
	}
	return raw, nil
}

// object keeps the fields of the named schema whose class is open, each projected by its own
// schema; a schema fields.yaml does not know keeps no field at all.
func (pj projection) object(raw json.RawMessage, ref string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("%s: %w", schemaName(ref), err)
	}
	schemaKey := schemaKeyPrefix + schemaName(ref)
	classes := spec.FieldClasses[schemaKey]
	schema := pj.registry.SchemaFromRef(ref)
	kept := make(map[string]json.RawMessage, len(fields))
	before, own := *pj.personal, false
	for name, v := range fields {
		class, ok := classes[name]
		if !ok || !slices.Contains(pj.open, class) && !slices.Contains(pj.parts[schemaKey], class) {
			continue
		}
		s := fieldSchema(schema, name)
		projected, err := pj.field(schemaKey, name, v, s)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", schemaName(ref), name, err)
		}
		if projected != nil {
			kept[name] = projected
			// The objects under a field of a named schema tell for themselves.
			own = own || IsPersonal(class) && !NamesSchema(s) && !saysNothing(projected)
		}
	}
	if own {
		*pj.personal = before + 1
	}
	return marshal(kept)
}

// saysNothing: the value is null, an empty text, list or object, or 0, which stands for no account.
func saysNothing(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", `""`, "[]", "{}", "0":
		return true
	}
	return false
}

// field projects v, the value of the open field name, by the field's schema s; schemaKey names
// the object's schema as fields.yaml does. An IP field goes as networks unless the answer
// keeps addresses whole, a device's only as a handle, the admin's own fields only where they show;
// nil: nothing of v goes out.
func (pj projection) field(schemaKey, name string, v json.RawMessage, s *huma.Schema) (json.RawMessage, error) {
	if pj.cutIPs && slices.Contains(ipFields[schemaKey], name) {
		return networks(v)
	}
	if slices.Contains(deviceFields[schemaKey], name) {
		return deviceHandle(v), nil
	}
	if !pj.fieldValues && slices.Contains(fieldValues[schemaKey], name) {
		return json.RawMessage("{}"), nil
	}
	return pj.value(v, s)
}

// deviceHandle is the value of a field of deviceFields that holds a device's handle, or "" of the place
// the apps without an id share; nil for anything else.
func deviceHandle(raw json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(raw, &s) != nil || s != "" && !isHandle(s, DevicePrefix) {
		return nil
	}
	return raw
}

// networks is the value of an IP field with each address cut to its network (networkOf): a
// string, or a list of strings that keeps only its addresses; null stays null. A value that is
// neither an address nor a list is nil: what the panel cannot cut does not go out at all.
func networks(raw json.RawMessage) (json.RawMessage, error) {
	if isNull(raw) {
		return raw, nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return marshal(networksOf(list))
	}
	// Not a list: one address, or nothing.
	n, ok := networkOf(raw)
	if !ok {
		return nil, nil
	}
	return marshal(n)
}

// networksOf are the networks of the addresses of a list in its order, one for each address:
// two addresses of one network stay two, so how many are online is still known.
func networksOf(list []json.RawMessage) []string {
	cut := make([]string, 0, len(list))
	for _, e := range list {
		if n, ok := networkOf(e); ok {
			cut = append(cut, n)
		}
	}
	return cut
}

// networkOf is the network of the address a JSON string holds, in the form 198.51.100.0/24 or
// 2001:db8:1234::/48: the leading ipv4NetworkBits of IPv4 (an IPv4 address mapped into IPv6
// counts as IPv4), ipv6NetworkBits of IPv6, without a zone. A network in that very form stays: an
// answer kept for an Idempotency-Key is projected again as it is given again. ok is false for
// anything else.
func networkOf(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	if cut, err := netip.ParsePrefix(s); err == nil {
		return s, networkOfAddr(cut.Addr()) == cut
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", false
	}
	return networkOfAddr(addr.Unmap()).String(), true
}

func networkOfAddr(addr netip.Addr) netip.Prefix {
	bits := ipv6NetworkBits
	if addr.Is4() {
		bits = ipv4NetworkBits
	}
	return netip.PrefixFrom(addr, bits).Masked()
}

// list projects every element by the items' schema.
func (pj projection) list(raw json.RawMessage, items *huma.Schema) (json.RawMessage, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, err
	}
	for i, e := range elems {
		projected, err := pj.value(e, items)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		elems[i] = projected
	}
	return marshal(elems)
}

// mapOf projects every value of a map by the values' schema; the keys are data, not fields.
func (pj projection) mapOf(raw json.RawMessage, values *huma.Schema) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for k, v := range m {
		projected, err := pj.value(v, values)
		if err != nil {
			return nil, fmt.Errorf("[%q]: %w", k, err)
		}
		m[k] = projected
	}
	return marshal(m)
}

// fieldSchema is the schema of a field of s; nil keeps its value whole.
func fieldSchema(s *huma.Schema, name string) *huma.Schema {
	if s == nil {
		return nil
	}
	return s.Properties[name]
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// marshal writes JSON as huma does, without escaping <, > and & in strings.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
