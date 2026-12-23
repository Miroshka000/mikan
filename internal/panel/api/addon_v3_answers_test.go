package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/frontpage"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/sub/apps"
)

// answerCase is a call of an operation whose answer the run looks into. @n in the body is the
// number of the call: the addon and then the admin make an object each, with a name of its own.
type answerCase struct {
	op, path, body string
	// pause is how long the panel makes the second call wait.
	pause time.Duration
}

// With the widest grant there is, no answer holds the subscription's token, a slot's uuid, the
// REALITY key, an API key, a device's HWID, an address of a node or the password of an outbound;
// and no answer is empty for want of classes. Every read of the panel an addon may call is run,
// and the changes whose answers fields.yaml classed last. The addon calls it, and then the classes
// alone cut what the admin gets: a handler that hides more from an addon does not hide a wrong
// class (§6.4, §9.1). The same grant without the class pii opens nothing of who a person is.
func TestAddonV3AnswersHoldNoSecrets(t *testing.T) {
	w := newAnswersWorld(t)
	t.Cleanup(func() { frontpage.SetCustom(nil); frontpage.SetSite(nil) })
	shown, reads := map[string]bool{}, w.reads()
	run := func(c answerCase) {
		t.Run(c.op+c.path, func(t *testing.T) {
			whole := w.answers(t, c)
			for _, closed := range []map[string]string{w.secrets, w.personal} {
				for what, v := range closed {
					shown[what] = shown[what] || strings.Contains(whole, v)
				}
			}
		})
	}
	for _, c := range w.changes() {
		run(c)
	}
	w.addSites()
	for _, c := range reads {
		run(c)
	}
	// What no answer holds would pass whatever its class, so the admin's answers must have it:
	// all but the password of an outbound, which the panel shows nobody.
	for what, seen := range shown {
		if want := what != outboundPassword; seen != want {
			t.Errorf("the admin's answers hold %s: %v, want %v", what, seen, want)
		}
	}
	for _, list := range slices.Sorted(maps.Keys(w.lists)) {
		if !w.lists[list] && emptyLists[list] == "" {
			t.Errorf("%s is empty in every answer: put an object of it in the world, or a wrong class of its fields goes unseen", list)
		}
	}
	w.grantAll(w.nameless)
	for _, c := range reads {
		t.Run("without pii/"+c.op+c.path, func(t *testing.T) { w.namelessRead(t, c) })
	}
}

// emptyLists are the lists of objects this world leaves empty, by why.
var emptyLists = map[string]string{
	"NodeRoutingView.warnings": "codes of the panel alone (node_offline, geo_pending), nothing of the world",
	"SubPreview.notes":         "the Note routes-preview answers with, which is looked into there",
}

// needsPII are the operations a grant without the class pii does not open at all.
var needsPII = []string{"get-balance"}

// namelessRead makes the read as the addon whose grant has no class pii.
func (w *answersWorld) namelessRead(t *testing.T, c answerCase) {
	t.Helper()
	op := operationsOf(w.panel)[c.op]
	mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
	got := w.addon(op.Method, c.path, "")
	if slices.Contains(needsPII, c.op) {
		expect(t, "the addon without pii", got, http.StatusForbidden, "scope_denied")
		return
	}
	if got.status != http.StatusOK {
		t.Fatalf("the addon without pii: %d %s", got.status, got.body)
	}
	w.cutToGrant(t, "the answer to the addon without pii", w.nameless, mark.Scope, withoutOpenedLogs(c.op, got.body))
}

// answers makes the call as the addon and as the admin, holds what an addon gets of either to
// the grant, and returns the admin's answer whole.
func (w *answersWorld) answers(t *testing.T, c answerCase) string {
	t.Helper()
	op := operationsOf(w.panel)[c.op]
	if op == nil {
		t.Fatalf("%s is not registered", c.op)
	}
	mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
	asked := w.addon(op.Method, c.path, w.numbered(c.body))
	if asked.status < http.StatusOK || asked.status >= http.StatusMultipleChoices {
		t.Errorf("the addon: %d %s", asked.status, asked.body)
	} else {
		w.cutToGrant(t, "the addon's answer", w.full, mark.Scope, withoutOpenedLogs(c.op, asked.body))
	}
	w.clock.Add(int64(c.pause / time.Second))
	whole := w.admin(op.Method, c.path, w.numbered(c.body))
	if whole.status < http.StatusOK || whole.status >= http.StatusMultipleChoices {
		t.Fatalf("the admin: %d %s", whole.status, whole.body)
	}
	if answersAsIs(op, whole.status) {
		return whole.body // a text: the addon's own answer above is all there is
	}
	schemas, schema := w.panel.OpenAPI().Components.Schemas, v3auth.ResponseSchema(op, whole.status)
	for _, grant := range []addonauth.Grant{w.full, w.nameless} {
		cut, _, err := v3auth.NewProjector(schemas).Project(v3auth.Principal{IID: v3IID, Grant: grant}, mark.Scope, schema, []byte(whole.body))
		if err != nil {
			t.Fatal(err)
		}
		w.cutToGrant(t, "the admin's answer cut by the classes", grant, mark.Scope, withoutOpenedLogs(c.op, string(cut)))
	}
	w.noteLists(schemas, schema, decodeAny(t, whole.body))
	return whole.body
}

// noteLists marks in w.lists each list of objects an addon may see in v, an answer of schema s or
// a part of it: whether any answer had an object there.
func (w *answersWorld) noteLists(schemas huma.Registry, s *huma.Schema, v any) {
	switch {
	case s.Ref != "":
		name := s.Ref[strings.LastIndexByte(s.Ref, '/')+1:]
		object, _ := v.(jsonObject)
		for field, property := range schemas.SchemaFromRef(s.Ref).Properties {
			value, there := object[field]
			if !there || slices.Contains(neverOpenClasses, spec.FieldClasses[openAPIClassPrefix+name][field]) {
				continue
			}
			if property.Items != nil && property.Items.Ref != "" {
				list, _ := value.([]any)
				w.lists[name+"."+field] = w.lists[name+"."+field] || len(list) > 0
			}
			w.noteLists(schemas, property, value)
		}
	case s.Items != nil:
		list, _ := v.([]any)
		for _, e := range list {
			w.noteLists(schemas, s.Items, e)
		}
	case isMap(s):
		object, _ := v.(jsonObject)
		for _, e := range object {
			w.noteLists(schemas, s.AdditionalProperties.(*huma.Schema), e)
		}
	}
}

// withoutOpenedLogs is the answer of op without the logs of an app's report: users.link:read of the full
// grant opens them, the link in them among it. Who gets none is in TestAddonReadsAnAppReport.
func withoutOpenedLogs(op, body string) string {
	if op != "get-app-report" {
		return body
	}
	return openedLogs.ReplaceAllLiteralString(body, "")
}

var openedLogs = regexp.MustCompile(`"logs":"(?:[^"\\]|\\.)*",?`)

// numbered is body with the number of the call in place of @n.
func (w *answersWorld) numbered(body string) string {
	return strings.ReplaceAll(body, "@n", strconv.FormatInt(w.keyCount.Add(1), 10))
}

// cutToGrant fails for an answer to an addon that holds a secret, what the grant does not open of
// a person under the scope, or no field at all.
func (w *answersWorld) cutToGrant(t *testing.T, what string, grant addonauth.Grant, scope, body string) {
	t.Helper()
	closed := maps.Clone(w.secrets)
	if spec.Scopes[scope].BaseFields != spec.FieldPii && !slices.Contains(grant[scope].Fields, addonauth.ClassPII) {
		maps.Copy(closed, w.personal)
	}
	if scope != "traffic.detail:read" { // elsewhere class pii opens an address as its network (§9.4)
		closed["an address of the subscriber"] = v3OnlineIPs[0]
	}
	for name, v := range closed {
		if strings.Contains(body, v) {
			t.Errorf("%s holds %s: %.2000s", what, name, body)
		}
	}
	if !holdsField(body) {
		t.Errorf("%s holds no field: %.2000s", what, body)
	}
}

// holdsField: the answer is an object with a field, a list with such an object, or a text. A page
// of a list ({"items": []}) is the objects it has.
func holdsField(body string) bool {
	var v any
	if json.Unmarshal([]byte(body), &v) != nil {
		return body != ""
	}
	if page, ok := v.(jsonObject); ok {
		if items, ok := page["items"]; ok {
			v = items
		}
	}
	if list, ok := v.([]any); ok && len(list) > 0 {
		v = list[0]
	}
	object, ok := v.(map[string]any)
	return ok && len(object) > 0
}

// reads are every GET an addon may call that answers with JSON or a text, of each object of the
// world its path takes: a read that comes later is run too.
func (w *answersWorld) reads() []answerCase {
	objects := map[string][]any{"/api/v1/users/": {w.user}, "/api/v1/nodes/": {v3Node, w.far}, "/api/v1/groups/": {w.group}, "/api/v1/inbounds/": {w.inbound},
		"/api/v1/app-reports/": {w.report}, "/api/v1/balances/": {answersAccount}, "/api/v1/sub-templates/": {w.profile}, "/api/v1/sub-templates/ready/": {"mikan-clash", "privwl-blocked"}}
	var out []answerCase
	ops := operationsOf(w.panel)
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		op := ops[id]
		mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
		text := op.Responses["200"] != nil && op.Responses["200"].Content["text/plain"] != nil
		if op.Method != http.MethodGet || mark.Scope == "" || mark.AddonOnly || v3auth.ResponseSchema(op, http.StatusOK) == nil && !text {
			continue
		}
		prefix, rest, takesObject := strings.Cut(op.Path, "{")
		if !takesObject {
			out = append(out, answerCase{op: id, path: op.Path})
			continue
		}
		_, suffix, _ := strings.Cut(rest, "}")
		for _, object := range objects[prefix] {
			out = append(out, answerCase{op: id, path: fmt.Sprint(prefix, object, suffix)})
		}
		if len(objects[prefix]) == 0 {
			w.t.Errorf("%s: the world has no object for %s", id, op.Path)
		}
	}
	return out
}

// changes are the calls that are no reads: every one whose answer was empty before its schemas
// had classes, and the ones that answer with a node or an inbound.
func (w *answersWorld) changes() []answerCase {
	w.t.Helper()
	return slices.Concat(w.nodeCalls(), w.userCalls(), w.trafficCalls(), w.routingCalls(), w.templateCalls(), w.pageCalls())
}

func (w *answersWorld) nodeCalls() []answerCase {
	far := fmt.Sprintf("/api/v1/nodes/%d", w.far)
	return []answerCase{
		{op: "check-node", path: far + "/check"},
		{op: "check-node-russia", path: far + "/check-russia"},
		{op: "check-node-geo", path: far + "/geo"},
		{op: "check-node-regions", path: far + "/regions"},
		{op: "run-node-speedtest", path: far + "/speedtest", pause: speedTestCooldown},
		{op: "set-node-balance", path: far + "/balance", body: `{"group":"` + answersGroup + `","capacity":10}`},
		{op: "redistribute-balance", path: "/api/v1/balance/" + answersGroup + "/redistribute"},
		{op: "update-inbound", path: fmt.Sprintf("/api/v1/inbounds/%d", w.inbound), body: `{"enabled":true}`},
	}
}

func (w *answersWorld) userCalls() []answerCase {
	user := fmt.Sprintf("/api/v1/users/%d", w.user)
	return []answerCase{
		{op: "rename-device", path: fmt.Sprintf("%s/bound-devices/%d", user, w.spare), body: `{"name":"phone"}`},
		{op: "reset-user-connections", path: user + "/reset-connections", body: `{}`},
		{op: "lift-torrent-ban", path: user + "/torrent-ban/lift"},
		// The bound device: any other finds the trial's one place taken and gets no servers.
		{op: "user-sub-preview", path: user + "/sub-preview", body: `{"user_agent":"clash-verge/v2.4.0","headers":[{"name":"X-Hwid","value":"` + answersHWID + `"}]}`},
		{op: "set-next-tariff", path: user + "/next-tariff", body: fmt.Sprintf(`{"tariff_id":%d}`, w.tariff)},
		{op: "create-users-batch", path: "/api/v1/users/batch", body: fmt.Sprintf(`{"count":2,"name_pattern":"batch @n-{n}","tariff_id":%d}`, w.tariff)},
		{op: "create-user-template", path: "/api/v1/user-templates", body: fmt.Sprintf(`{"name":"Office @n","tariff_id":%d}`, w.tariff)},
		{op: "update-user-template", path: fmt.Sprintf("/api/v1/user-templates/%d", w.template), body: fmt.Sprintf(`{"name":"Branch","tariff_id":%d}`, w.tariff)},
		{op: "telegram-preview", path: "/api/v1/telegram/preview", body: `{"text":"**hello**"}`},
	}
}

func (w *answersWorld) trafficCalls() []answerCase {
	hosts := fmt.Sprintf("/api/v1/inbounds/%d/hosts", w.inbound)
	host := w.create(hosts, map[string]any{"address": "cdn.example.com", "port": 443, "sni": "", "host": "", "fingerprint": ""})
	section := w.create("/api/v1/sections", map[string]any{"name": "Fast"})
	return []answerCase{
		{op: "update-exit-dns", path: "/api/v1/exit-dns", body: `{"resolver":"custom","servers":["1.1.1.1"],"sniff":true}`},
		{op: "update-filters", path: "/api/v1/filters",
			body: fmt.Sprintf(`{"egress":{"enabled":true,"mail":true,"ports":["6881"],"networks":[],"domains":[],"rules":[{"kind":"domain","value":"example.org","scope":"only","users":[%d]}]}}`, w.user)},
		{op: "set-site-filter", path: "/api/v1/filters/site", body: fmt.Sprintf(`{"user_id":%d,"domain":"casino.example","action":"block"}`, w.user)},
		{op: "update-torrent", path: "/api/v1/torrent", body: fmt.Sprintf(`{"enabled":true,"exempt":[%d]}`, w.user)},
		{op: "put-traffic-detail", path: "/api/v1/traffic-detail", body: `{"enabled":true,"days":7}`},
		{op: "clear-traffic-detail", path: "/api/v1/traffic-detail/sites"},
		{op: "add-inbound-host", path: hosts, body: `{"address":"cdn@n.example.com","port":443,"sni":"","host":"","fingerprint":""}`},
		{op: "update-inbound-host", path: fmt.Sprintf("%s/%d", hosts, host), body: `{"address":"cdn.example.com","port":8443,"sni":"","host":"","fingerprint":""}`},
		{op: "create-section", path: "/api/v1/sections", body: `{"name":"Fast @n"}`},
		{op: "update-section", path: fmt.Sprintf("/api/v1/sections/%d", section), body: `{"prefix":"F "}`},
	}
}

func (w *answersWorld) routingCalls() []answerCase {
	outbound := `{"name":"%s","type":"socks5","server":"proxy.example.com","port":1080,"config":{"username":"u"},"secret":"` + answersProxyPass + `","enabled":true}`
	const group, rule = `{"name":"%s","strategy":"fallback","members":["direct"],"enabled":true}`, `{"enabled":true,"match":{"domains":["example.com"]},"target_kind":"direct"}`
	proxies, groups, profiles := "/api/v1/routing/outbounds", "/api/v1/routing/groups", "/api/v1/routing/profiles"
	proxy := w.create(proxies, json.RawMessage(fmt.Sprintf(outbound, "Proxy")))
	way := w.create(groups, json.RawMessage(fmt.Sprintf(group, "Ways")))
	profile := w.create(profiles, map[string]any{"name": "Main"})
	rules := fmt.Sprintf("%s/%d/rules", profiles, profile)
	first := w.create(rules, json.RawMessage(rule))
	return []answerCase{
		{op: "create-routing-outbound", path: proxies, body: fmt.Sprintf(outbound, "Proxy @n")},
		{op: "update-routing-outbound", path: fmt.Sprintf("%s/%d", proxies, proxy), body: fmt.Sprintf(outbound, "Proxy")},
		{op: "create-routing-group", path: groups, body: fmt.Sprintf(group, "Ways @n")},
		{op: "update-routing-group", path: fmt.Sprintf("%s/%d", groups, way), body: fmt.Sprintf(group, "Ways")},
		{op: "create-routing-profile", path: profiles, body: `{"name":"Main @n"}`},
		{op: "update-routing-profile", path: fmt.Sprintf("%s/%d", profiles, profile), body: `{"name":"Main"}`},
		{op: "create-routing-rule", path: rules, body: rule},
		{op: "update-routing-rule", path: fmt.Sprintf("%s/%d", rules, first), body: rule},
		{op: "put-node-routing", path: fmt.Sprintf("/api/v1/nodes/%d/routing", w.far), body: fmt.Sprintf(`{"profiles":[{"profile_id":%d,"enabled":true}]}`, profile)},
		{op: "routes-preview", path: "/api/v1/settings/routes/preview", body: `{"sub_routing":"ru_direct","sub_routes":{}}`},
	}
}

func (w *answersWorld) templateCalls() []answerCase {
	key := "# key " + w.secrets["the REALITY key"]
	snippet := w.create("/api/v1/sub-snippets", map[string]any{"slug": "keys", "name": "Keys", "core": "all", "body": key})
	text, err := json.Marshal(w.starter() + "\n# controller at " + answersNodeHost)
	if err != nil {
		w.t.Fatal(err)
	}
	return []answerCase{
		{op: "create-sub-template", path: "/api/v1/sub-templates", body: fmt.Sprintf(`{"core":"mihomo","name":"Own @n","body":%s}`, text)},
		{op: "update-sub-template", path: fmt.Sprintf("/api/v1/sub-templates/%d", w.profile), body: fmt.Sprintf(`{"body":%s}`, text)},
		{op: "preview-sub-template", path: "/api/v1/sub-templates/preview", body: `{"core":"mihomo"}`},
		{op: "create-sub-snippet", path: "/api/v1/sub-snippets", body: `{"slug":"keys-@n","name":"Keys","core":"all","body":"` + key + `"}`},
		{op: "update-sub-snippet", path: fmt.Sprintf("/api/v1/sub-snippets/%d", snippet), body: `{"body":"` + key + `"}`},
		{op: "put-sub-apps", path: "/api/v1/sub-apps", body: `{"blocked":["` + apps.Catalog[0].ID + `"],"text":"take another app"}`},
		{op: "put-sub-rules", path: "/api/v1/sub-rules",
			body: `{"builtin":true,"rules":[{"name":"old","enabled":true,"when":{"op":"and","conds":[{"header":"User-Agent","op":"contains","value":"Old"}],"groups":[{"op":"or","conds":[{"header":"User-Agent","op":"contains","value":"Old"}]}]},"do":{"respond":"403"}},` +
				`{"name":"own","enabled":true,"when":{"op":"and","conds":[{"header":"User-Agent","op":"contains","value":"Own"}],"groups":[]},"do":{"respond":"serve","headers":[{"name":"X-Own","value":"1"}]}}]}`},
		{op: "test-sub-rules", path: "/api/v1/sub-rules/test", body: `{"user_agent":"Old/1","headers":[]}`},
		{op: "test-sub-rules", path: "/api/v1/sub-rules/test", body: `{"user_agent":"Own/1","headers":[]}`},
	}
}

func (w *answersWorld) pageCalls() []answerCase {
	image := `{"data":"` + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n")) + `"}`
	const doc = `{"title":"%s","emoji":"","body":"Open the app","platform":"","published":true}`
	first := w.create("/api/v1/sub-docs", json.RawMessage(fmt.Sprintf(doc, "Start")))
	var page struct {
		Config json.RawMessage `json:"config"`
	}
	w.read("/api/v1/sub-page", &page)
	whole, groupPage := fmt.Sprintf(`{"config":%s}`, page.Config), fmt.Sprintf("/api/v1/groups/%d/page", w.group)
	return []answerCase{
		{op: "put-site-page", path: "/api/v1/settings/site-page",
			body: `{"doc":"{}","html":"<!doctype html><html><head><title>Bakery</title></head><body><p>Fresh bread</p></body></html>"}`},
		{op: "put-sub-page-image", path: "/api/v1/sub-page/images/logo", body: image},
		{op: "put-sub-page-app-icon", path: "/api/v1/sub-page/apps/happ/icon", body: image},
		{op: "update-sub-page", path: "/api/v1/sub-page", body: whole},
		{op: "update-sub-page-apps", path: "/api/v1/sub-page/apps", body: `{"presets":{"happ":{"icon":{"kind":"image"}}},"own":[{"id":"own-app","name":"Own","family":"mihomo","link":"clash://install-config?url={url_enc}",` +
			`"platforms":{"ios":{"note":"ours","downloads":[{"kind":"link","url":"https://example.com/app","label":"Get it"}]}}}]}`},
		{op: "put-group-page", path: groupPage, body: whole},
		{op: "put-group-page-image", path: groupPage + "/images/logo", body: image},
		{op: "create-sub-doc", path: "/api/v1/sub-docs", body: fmt.Sprintf(doc, "Start @n")},
		{op: "update-sub-doc", path: fmt.Sprintf("/api/v1/sub-docs/%d", first), body: fmt.Sprintf(doc, "Start")},
		{op: "order-sub-docs", path: "/api/v1/sub-docs/order", body: fmt.Sprintf(`{"ids":[%d]}`, first)},
	}
}
