package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/sub/apps"
)

// jsonObject is an object of an answer or a body as JSON has it.
type jsonObject = map[string]any

// rewrite is an object a scope of the official and verified addons replaces whole: the read that
// shows it, the write that takes it, and the write's body made of what the read answers.
type rewrite struct {
	name, op, read, write string
	back                  func(read any) jsonObject
}

// neverSent are the fields of the writes no body needs: a secret or the admin's note, which no read
// shows, is kept when left out, and the fingerprint of a host is deprecated and not used.
var neverSent = []string{"update-routing-outbound.secret", "update-routing-outbound.clear_secret", "update-user-template.note", "update-inbound-host.fingerprint"}

// An addon that writes back what it read changes nothing (step 7, part A8): each object of
// traffic-control:write and pages:write and a template of clients (org:write) is replaced whole,
// so a field a class cuts out of the read would be erased by the write. Every field of the writes
// is set somewhere in this world, or its loss would go unseen.
func TestAddonV3WritingBackWhatItReadChangesNothing(t *testing.T) {
	w := newAnswersWorld(t)
	sent := map[string]bool{}
	for _, r := range slices.Concat(w.trafficRewrites(), w.routingRewrites(), w.pageRewrites(), w.templateRewrites()) {
		t.Run(r.name, func(t *testing.T) {
			before := w.seenByAdmin(t, r.read)
			got := w.addon(http.MethodGet, r.read, "")
			if got.status != http.StatusOK {
				t.Fatalf("the read: %d %s", got.status, got.body)
			}
			body := r.back(decodeAny(t, got.body))
			op := operationsOf(w.panel)[r.op]
			noteSent(sent, w.panel.OpenAPI().Components.Schemas, op.RequestBody.Content["application/json"].Schema, body, r.op)
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if got := w.addon(op.Method, r.write, string(raw)); got.status < http.StatusOK || got.status >= http.StatusMultipleChoices {
				t.Fatalf("the write of %s: %d %s", raw, got.status, got.body)
			}
			if after := w.seenByAdmin(t, r.read); !reflect.DeepEqual(after, before) {
				t.Errorf("the write of %s changed the object:\nwas %v\nnow %v", raw, before, after)
			}
		})
	}
	for _, field := range slices.Sorted(maps.Keys(sent)) {
		if !sent[field] && !slices.Contains(neverSent, field) {
			t.Errorf("%s is in no body an addon wrote back: its class cuts it, or this world leaves it empty", field)
		}
	}
}

// seenByAdmin is the admin's answer of path without the times of the changes.
func (w *answersWorld) seenByAdmin(t *testing.T, path string) any {
	t.Helper()
	got := w.admin(http.MethodGet, path, "")
	if got.status != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, got.status, got.body)
	}
	return withoutTimes(decodeAny(t, got.body))
}

func decodeAny(t *testing.T, body string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	return v
}

// withoutTimes drops updated_at, which a write moves whatever it writes.
func withoutTimes(v any) any {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			withoutTimes(e)
		}
	case jsonObject:
		delete(v, "updated_at")
		for _, e := range v {
			withoutTimes(e)
		}
	}
	return v
}

// noteSent marks in sent each property of the body schema s by its path under where: whether v,
// the body or a part of it, has a value there.
func noteSent(sent map[string]bool, schemas huma.Registry, s *huma.Schema, v any, where string) {
	switch {
	case s.Ref != "":
		noteSent(sent, schemas, schemas.SchemaFromRef(s.Ref), v, where)
	case s.Items != nil:
		for _, e := range elementsOf(v) {
			noteSent(sent, schemas, s.Items, e, where)
		}
	case isMap(s):
		for _, e := range elementsOf(v) {
			noteSent(sent, schemas, s.AdditionalProperties.(*huma.Schema), e, where)
		}
	default:
		object, _ := v.(jsonObject)
		for name, property := range s.Properties {
			if name == "$schema" || property.Deprecated { // what is not used any more is not lost
				continue
			}
			at := where + "." + name
			sent[at] = sent[at] || !isEmpty(object[name])
			noteSent(sent, schemas, property, object[name], at)
		}
	}
}

// elementsOf are the elements of a list or the values of a map; one nil for none, so that what
// an element would hold is noted as not sent.
func elementsOf(v any) []any {
	list, _ := v.([]any)
	if object, ok := v.(jsonObject); ok {
		list = slices.Collect(maps.Values(object))
	}
	if len(list) == 0 {
		return []any{nil}
	}
	return list
}

// isEmpty: v is what a field left out of a body comes to.
func isEmpty(v any) bool {
	switch v := v.(type) {
	case []any:
		return len(v) == 0
	case jsonObject:
		return len(v) == 0
	}
	return v == nil || v == false || v == "" || v == 0.0
}

// pick makes a body of the fields names of the answer.
func pick(names ...string) func(any) jsonObject {
	return func(read any) jsonObject {
		object, _ := read.(jsonObject)
		out := jsonObject{}
		for _, name := range names {
			if v, ok := object[name]; ok {
				out[name] = v
			}
		}
		return out
	}
}

// ofItem is back for the object id of the answer's list.
func ofItem(id int64, back func(any) jsonObject) func(any) jsonObject {
	return func(read any) jsonObject { return back(itemOf(read, id)) }
}

// itemOf is the object id of a list, the answer itself or its items.
func itemOf(read any, id int64) any {
	if object, ok := read.(jsonObject); ok {
		read = object["items"]
	}
	list, _ := read.([]any)
	for _, e := range list {
		if object, ok := e.(jsonObject); ok && object["id"] == float64(id) {
			return e
		}
	}
	return nil
}

// column is a body of one list under name: the field of each object of the answer's list.
func column(name, field string) func(any) jsonObject {
	return func(read any) jsonObject {
		if object, ok := read.(jsonObject); ok {
			read = object["items"]
		}
		list, _ := read.([]any)
		out := make([]any, 0, len(list))
		for _, e := range list {
			out = append(out, e.(jsonObject)[field])
		}
		return jsonObject{name: out}
	}
}

// save writes body as the admin.
func (w *answersWorld) save(method, path string, body any) {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	if got := w.admin(method, path, string(raw)); got.status < http.StatusOK || got.status >= http.StatusMultipleChoices {
		w.t.Fatalf("%s %s: %d %s", method, path, got.status, got.body)
	}
}

// trafficRewrites are the filters, the DNS at the exit, the hosts and the order of the servers,
// the balance, the pools, the apps and the response rules, each saved with every field it has.
func (w *answersWorld) trafficRewrites() []rewrite {
	w.t.Helper()
	const dns, filters, detail, torrent = "/api/v1/exit-dns", "/api/v1/filters", "/api/v1/traffic-detail", "/api/v1/torrent"
	w.save(http.MethodPut, dns, jsonObject{"resolver": "custom", "servers": []string{"https://1.1.1.1/dns-query"}, "sniff": true})
	w.save(http.MethodPatch, filters, jsonObject{
		"egress": jsonObject{"enabled": true, "mail": true, "ports": []string{"6881"}, "networks": []string{"198.51.100.0/24"}, "domains": []string{"example.org"},
			"rules": []any{jsonObject{"kind": "domain", "value": "example.com", "scope": "only", "users": []int64{w.user}, "folders": []int64{w.folder},
				"groups": []int64{w.group}, "tariffs": []int64{w.tariff}}}},
		"ingress": jsonObject{"enabled": true, "allow": true, "networks": []string{"192.0.2.0/24"}}})
	w.save(http.MethodPut, detail, jsonObject{"enabled": true, "days": 7})
	w.save(http.MethodPatch, torrent, jsonObject{"enabled": true, "ban_minutes": 10, "exempt": []int64{w.user}})
	return slices.Concat([]rewrite{
		{name: "exit dns", op: "update-exit-dns", read: dns, write: dns, back: pick("resolver", "servers", "sniff")},
		{name: "filters", op: "update-filters", read: filters, write: filters, back: pick("egress", "ingress")},
		{name: "traffic detail", op: "put-traffic-detail", read: detail, write: detail, back: pick("enabled", "days")},
		{name: "torrent", op: "update-torrent", read: torrent, write: torrent, back: func(read any) jsonObject {
			body := pick("enabled", "ban_minutes")(read)
			maps.Copy(body, column("exempt", "id")(jsonObject{"items": read.(jsonObject)["exempt"]}))
			return body
		}},
		{name: "node balance", op: "set-node-balance", read: "/api/v1/nodes", write: fmt.Sprintf("/api/v1/nodes/%d/balance", w.far), back: ofItem(w.far, func(read any) jsonObject {
			return jsonObject{"group": read.(jsonObject)["balance_group"], "capacity": read.(jsonObject)["capacity"]}
		})},
	}, w.poolRewrites(), w.hostRewrites(), w.ruleRewrites())
}

// poolRewrites are a group of servers with a protocol in it and a tariff that has it apart.
func (w *answersWorld) poolRewrites() []rewrite {
	w.t.Helper()
	inbounds, tariffs := fmt.Sprintf("/api/v1/pools/%d/inbounds", w.pool), fmt.Sprintf("/api/v1/pools/%d/tariffs", w.pool)
	w.save(http.MethodPut, inbounds, jsonObject{"inbound_ids": []int64{w.inbound}})
	w.save(http.MethodPut, tariffs, jsonObject{"tariffs": []any{jsonObject{"tariff_id": w.tariff, "mode": "own", "traffic_limit": 1 << 30}}})
	return []rewrite{
		{name: "pool", op: "set-pool-inbounds", read: "/api/v1/pools", write: inbounds, back: ofItem(w.pool, pick("inbound_ids"))},
		{name: "pool in tariffs", op: "set-pool-tariffs", read: "/api/v1/tariffs", write: tariffs, back: func(read any) jsonObject {
			out := []any{}
			for _, tariff := range read.([]any) {
				for _, setting := range tariff.(jsonObject)["pools"].([]any) {
					body := pick("mode", "traffic_limit")(setting)
					body["tariff_id"] = tariff.(jsonObject)["id"]
					out = append(out, body)
				}
			}
			return jsonObject{"tariffs": out}
		}},
	}
}

// hostRewrites are a host with every field a host may have, the servers and the sections in their order.
func (w *answersWorld) hostRewrites() []rewrite {
	w.t.Helper()
	const order, sections = "/api/v1/inbounds/order", "/api/v1/sections"
	section := w.create(sections, jsonObject{"name": "Fast"})
	inbound, err := domain.NewInbounds(w.st, nil, w.now).Create(w.t.Context(), domain.NewInbound{Preset: "vless_tls_ws"})
	if err != nil {
		w.t.Fatal(err)
	}
	hosts := fmt.Sprintf("/api/v1/inbounds/%d/hosts", inbound.ID)
	fields := []string{"address", "addresses", "port", "sni", "snis", "host", "name", "alpn", "ip_version", "mux", "cdn", "fragment", "states", "trial",
		"group_mode", "groups", "section_id"}
	host := w.create(hosts, jsonObject{"address": "a.example.com", "addresses": []string{"b.example.com"}, "port": 8443, "sni": "s.example.com", "snis": []string{"n.example.com"},
		"host": "h.example.com", "name": "NL {left}", "alpn": []string{"http/1.1"}, "ip_version": "ipv4", "cdn": true, "fragment": "record",
		"mux": jsonObject{"enabled": true, "protocol": "smux", "padding": true}, "states": []string{"active"}, "trial": "never", "group_mode": "only", "groups": []int64{w.group}, "section_id": section})
	return []rewrite{
		{name: "host", op: "update-inbound-host", read: hosts, write: fmt.Sprintf("%s/%d", hosts, host), back: ofItem(host, pick(fields...))},
		{name: "server order", op: "order-servers", read: order, write: order, back: func(read any) jsonObject {
			body := column("host_ids", "host_id")(read)
			maps.Copy(body, column("section_ids", "section_id")(read))
			return body
		}},
		{name: "section order", op: "order-sections", read: sections, write: sections + "/order", back: column("ids", "id")},
	}
}

// ruleRewrites are the blocked apps and the rules of the answers to a subscription's request:
// what one of the rules does leaves no room for what the others do.
func (w *answersWorld) ruleRewrites() []rewrite {
	w.t.Helper()
	const list, blocked = "/api/v1/sub-rules", "/api/v1/sub-apps"
	conds := []any{jsonObject{"header": "User-Agent", "op": "contains", "value": "Old", "not": true},
		jsonObject{"kind": "tariff", "op": "equals", "value": strconv.FormatInt(w.tariff, 10)}}
	rule := func(name string, do jsonObject) jsonObject {
		return jsonObject{"name": name, "enabled": true, "do": do,
			"when": jsonObject{"op": "and", "conds": conds, "groups": []any{jsonObject{"op": "or", "conds": conds}}}}
	}
	w.save(http.MethodPut, blocked, jsonObject{"blocked": []string{apps.Catalog[0].ID}, "text": "take another app"})
	w.save(http.MethodPut, list, jsonObject{"builtin": true, "rules": []any{
		rule("profile", jsonObject{"respond": "serve", "format": "clash", "skip_hwid": true, "template": w.profile, "headers": []any{jsonObject{"name": "X-Own", "value": "1"}}}),
		rule("stub", jsonObject{"respond": "stub", "text": "not supported"}),
		rule("page", jsonObject{"respond": "html", "html": "<p>hello</p>"})}})
	return []rewrite{
		{name: "blocked apps", op: "put-sub-apps", read: blocked, write: blocked, back: func(read any) jsonObject {
			body, ids := pick("text")(read), []any{}
			for _, app := range read.(jsonObject)["apps"].([]any) {
				if app.(jsonObject)["blocked"] == true {
					ids = append(ids, app.(jsonObject)["id"])
				}
			}
			body["blocked"] = ids
			return body
		}},
		{name: "response rules", op: "put-sub-rules", read: list, write: list, back: pick("rules", "builtin")},
	}
}

// routingRewrites are the external proxies of every kind, the groups, a profile with a rule of
// every condition, and the profiles of a node.
func (w *answersWorld) routingRewrites() []rewrite {
	w.t.Helper()
	const proxies, groups, profiles = "/api/v1/routing/outbounds", "/api/v1/routing/groups", "/api/v1/routing/profiles"
	var out []rewrite
	outbounds := outboundsOfEveryKind()
	for _, name := range slices.Sorted(maps.Keys(outbounds)) {
		o := outbounds[name]
		o["name"], o["server"], o["port"], o["enabled"], o["note"], o["ip_version"] = name, "proxy.example.com", 1080, true, "paid till May", "ipv4"
		id := w.create(proxies, o)
		out = append(out, rewrite{name: "outbound " + name, op: "update-routing-outbound", read: proxies, write: fmt.Sprintf("%s/%d", proxies, id),
			back: ofItem(id, pick("name", "type", "server", "port", "ip_version", "config", "enabled", "note"))})
	}
	group := w.create(groups, jsonObject{"name": "Ways", "strategy": "load-balance", "members": []string{"warp", "direct"}, "test_url": "https://www.gstatic.com/generate_204",
		"interval_sec": 60, "tolerance_ms": 20, "lb_strategy": "round-robin", "enabled": true})
	profile := w.create(profiles, jsonObject{"name": "Main", "description": "for everyone"})
	rules, node := fmt.Sprintf("%s/%d/rules", profiles, profile), fmt.Sprintf("/api/v1/nodes/%d/routing", w.far)
	rule := w.create(rules, jsonObject{"enabled": true, "name": "All", "note": "asked by the office", "target_kind": "group", "target_id": group, "match": jsonObject{
		"domains": []string{"example.com"}, "domain_suffixes": []string{"example.org"}, "domain_keywords": []string{"video"}, "geosites": []string{"youtube"}, "geoips": []string{"ru"},
		"ip_cidrs": []string{"198.51.100.0/24"}, "dst_ports": []string{"443"}, "network": "tcp", "inbound_ids": []int64{w.inbound}, "user_ids": []int64{w.user},
		"group_ids": []int64{w.group}, "tariff_ids": []int64{w.tariff}, "invert": true}})
	w.save(http.MethodPut, node, jsonObject{"profiles": []any{jsonObject{"profile_id": profile, "enabled": true}}})
	inProfile := func(back func(any) jsonObject) func(any) jsonObject {
		return ofItem(profile, func(read any) jsonObject { return back(read.(jsonObject)["rules"]) })
	}
	return append(out,
		rewrite{name: "group", op: "update-routing-group", read: groups, write: fmt.Sprintf("%s/%d", groups, group),
			back: ofItem(group, pick("name", "strategy", "members", "test_url", "interval_sec", "tolerance_ms", "lb_strategy", "enabled"))},
		rewrite{name: "profile", op: "update-routing-profile", read: profiles, write: fmt.Sprintf("%s/%d", profiles, profile), back: ofItem(profile, pick("name", "description"))},
		rewrite{name: "rule", op: "update-routing-rule", read: profiles, write: fmt.Sprintf("%s/%d", rules, rule),
			back: inProfile(ofItem(rule, pick("enabled", "name", "match", "target_kind", "target_id", "note")))},
		rewrite{name: "rule order", op: "order-routing-rules", read: profiles, write: rules + "/order", back: inProfile(column("ids", "id"))},
		rewrite{name: "node routing", op: "put-node-routing", read: node, write: node, back: pick("profiles")})
}

// outboundsOfEveryKind are external proxies that take between them every setting there is.
func outboundsOfEveryKind() map[string]jsonObject {
	const uuid = "0f2e4c6a-1b3d-4e5f-8a9b-0c1d2e3f4a5b"
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	return map[string]jsonObject{
		"socks": {"type": "socks5", "secret": answersProxyPass, "config": jsonObject{"username": "u", "udp": true}},
		"ss":    {"type": "shadowsocks", "secret": answersProxyPass, "config": jsonObject{"cipher": "aes-128-gcm"}},
		"vless": {"type": "vless", "secret": uuid, "config": jsonObject{"flow": "xtls-rprx-vision", "tls": true, "sni": "s.example.com", "fingerprint": "chrome",
			"reality_public_key": key, "reality_short_id": "a1b2"}},
		"ws":   {"type": "vless", "secret": uuid, "config": jsonObject{"network": "ws", "path": "/ws", "host": "h.example.com", "tls": true, "alpn": []string{"http/1.1"}}},
		"grpc": {"type": "vless", "secret": uuid, "config": jsonObject{"network": "grpc", "service_name": "grpc", "tls": true}},
		"xhttp": {"type": "vless", "secret": uuid, "config": jsonObject{"network": "xhttp", "path": "/xh", "host": "x.example.com", "mode": "stream-up",
			"tls": true, "sni": "x.example.com"}},
	}
}

// pageRewrites are the subscription page, a group's own page, the apps and the instructions.
func (w *answersWorld) pageRewrites() []rewrite {
	w.t.Helper()
	const site, own, docs = "/api/v1/sub-page", "/api/v1/sub-page/apps", "/api/v1/sub-docs"
	group := fmt.Sprintf("/api/v1/groups/%d/page", w.group)
	w.save(http.MethodPut, site+"/images/logo", jsonObject{"data": base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n"))})
	doc := w.create(docs, jsonObject{"title": "Start", "emoji": "🍊", "body": "Open the app", "platform": "ios", "published": true,
		"i18n": jsonObject{"en": jsonObject{"title": "Start", "body": "Open the app"}}})
	brand := jsonObject{"config": wholePage(), "brand": "Mikan", "brand_accent": "#FF8800"}
	w.save(http.MethodPut, site, brand)
	w.save(http.MethodPut, group, jsonObject{"config": wholePage(), "brand": "VIP", "brand_accent": "#0088FF"})
	download := []any{jsonObject{"kind": "link", "url": "https://example.com/app", "label": "Get it", "i18n": jsonObject{"en": jsonObject{"label": "Get it"}}}}
	w.save(http.MethodPut, own, jsonObject{
		"presets": jsonObject{"happ": jsonObject{"icon": jsonObject{"kind": "emoji", "emoji": "🍊"}, "platforms": jsonObject{"ios": jsonObject{"downloads": download, "doc": doc}}}},
		"own": []any{jsonObject{"id": "own-app", "name": "Own", "family": "mihomo", "icon": jsonObject{"kind": "emoji", "emoji": "🍊"}, "link": "clash://install-config?url={url_enc}",
			"platforms": jsonObject{"ios": jsonObject{"note": "ours", "i18n": jsonObject{"en": jsonObject{"note": "ours"}}, "downloads": download, "doc": doc}}}}})
	return []rewrite{
		{name: "subscription page", op: "update-sub-page", read: site, write: site, back: pick("config", "brand", "brand_accent")},
		{name: "group page", op: "put-group-page", read: group, write: group, back: func(read any) jsonObject {
			body := pick("config")(read)
			body["brand"], body["brand_accent"] = read.(jsonObject)["own_brand"], read.(jsonObject)["own_brand_accent"]
			return body
		}},
		{name: "page apps", op: "update-sub-page-apps", read: own, write: own, back: func(read any) jsonObject {
			document, _ := read.(jsonObject)["apps"].(jsonObject)
			return document
		}},
		{name: "instruction", op: "update-sub-doc", read: docs, write: fmt.Sprintf("%s/%d", docs, doc),
			back: ofItem(doc, pick("title", "emoji", "body", "i18n", "platform", "published"))},
		{name: "instruction order", op: "order-sub-docs", read: docs, write: docs + "/order", back: column("ids", "id")},
	}
}

// templateRewrites are a template of clients with every field it has, the admin's note among them.
func (w *answersWorld) templateRewrites() []rewrite {
	w.t.Helper()
	const templates = "/api/v1/user-templates"
	id := w.create(templates, jsonObject{"name": "Reseller", "name_pattern": "reseller-{n}", "tariff_id": w.tariff, "traffic_limit": 1 << 30, "device_limit": 2, "device_mode": "bound", "ip_limit": 3,
		"speed_limit": 50, "reset_strategy": "month_start", "term_days": 30, "starts_on_connect": true, "folder_id": w.folder, "group_id": w.group, "tags": []string{"eu"}, "note": "paid by the office"})
	return []rewrite{{name: "template of clients", op: "update-user-template", read: templates, write: fmt.Sprintf("%s/%d", templates, id),
		back: ofItem(id, pick("name", "name_pattern", "tariff_id", "traffic_limit", "device_limit", "device_mode", "ip_limit", "speed_limit", "reset_strategy", "term_days", "starts_on_connect", "folder_id",
			"group_id", "tags", "note"))}}
}

// wholePage is a page's document with every setting it has.
func wholePage() jsonObject {
	list := jsonObject{"order": []string{"happ"}, "hidden": []string{"koala"}}
	return jsonObject{
		"look": jsonObject{"palette": "ocean", "mode": "dark", "accent": "brand", "font": "system", "radius": "small", "cards": "solid",
			"background": jsonObject{"kind": "gradient", "from": "#112233", "to": "#445566", "angle": 90, "dim": 10}},
		"brand": jsonObject{"logo": "image", "emoji": "🍊", "subtitle": "fast", "i18n": jsonObject{"en": jsonObject{"subtitle": "fast"}}},
		"blocks": []any{
			jsonObject{"id": "text-a", "type": "text", "on": true, "title": "News", "text": "**hello**", "i18n": jsonObject{"en": jsonObject{"title": "News", "text": "hello"}}},
			jsonObject{"id": "links-a", "type": "links", "on": true, "title": "Links", "links": []any{
				jsonObject{"label": "Site", "url": "https://example.com", "emoji": "🍊", "i18n": jsonObject{"en": jsonObject{"label": "Site"}}}}}},
		"apps": jsonObject{"platform": "ios", "ios": list, "android": list, "windows": list, "macos": list, "linux": list, "qr": true, "downloads_off": true},
		"og":   jsonObject{"title": "Page", "description": "A page", "image": true},
		"css":  "body { color: red }",
	}
}
