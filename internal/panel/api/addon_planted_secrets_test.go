package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

// What the panel never shows an addon, by the field it lies in (§9.1: the classes secret, credential and
// admin): each value is found nowhere else.
const (
	plantedBotToken    = "123456789:AAplantedplantedplantedplantedplantd"
	plantedAdminPath   = "planted-admin-path"
	plantedDiscord     = "https://discord.com/api/webhooks/1/planted-webhook"
	plantedAdminChat   = 777_000_777_000
	plantedProviderKey = "planted-key-of-the-provider"
	plantedOwnKey      = "planted-key-of-the-addon"
	plantedNote        = "planted-note"
	plantedContact     = "planted-contact@example.com"
	plantedPayload     = "planted-payload"
	plantedPayURL      = "https://pay.example.com/planted"
	plantedRevert      = "planted-revert"
	plantedPhoto       = "planted-photo"
	plantedField       = "planted-value-of-a-field"
	plantedClientHost  = "vip.example.com" // of the group update-group makes
)

// plantedMenu is the message of the addon with its menu.
const plantedMenu = 991

// shownElsewhere are what the admin's own answers to the reads of the test do not hold: the panel shows it
// in another place, or to nobody.
var shownElsewhere = []string{"the bot's token", "the chat of the alerts", "the admin path", "the Discord webhook", "the key of a provider", "a key of the addon",
	"a provider's payload", "a link to pay", "the state before a payment", "a screenshot", "a slot's uuid", outboundPassword}

// atRest are the secrets the database has encrypted.
var atRest = []string{"the key of a provider", "a key of the addon"}

// untoldEvents are the types of events nothing in the test brings about: their data are numbers, codes and
// names of the panel's own (events/types.go).
var untoldEvents = []string{"account.linked", "node.down", "node.up", "payment.failed", "promo.redeemed", "traffic.100", "traffic.90", "trial.not_given",
	"user.expired", "user.expiring", "user.removed", "user.started"}

// addonBodies are the calls of testdata/action_calls.json with a field that is the admin's alone, as an
// addon makes them; "" leaves the call out, for nothing else is in it.
var addonBodies = map[string]string{
	"grant-user-boost": addonBoost, "update-user/with own fields": `{"custom_fields": {"city": "Kazan"}}`, "update-inbound": `{"enabled": true}`,
	"update-inbound/the labels alone": "", "update-group/its appearance": "",
}

// plantedWorld is answersWorld as the widest community addon meets it, with something in every field
// closed to it and the calls of testdata/action_calls.json.
type plantedWorld struct {
	*answersWorld
	matrix *matrixWorld
}

func newPlantedWorld(t *testing.T) *plantedWorld {
	t.Helper()
	nodes := &answersNodes{}
	v := newV3World(t, wholePanel, func(_ *v3World, d *Deps) { d.Nodes = nodes })
	w := &plantedWorld{answersWorld: answersOver(v, func(w *answersWorld) { *nodes = *w.nodes() }), matrix: matrixOver(t, v)}
	w.outbox.Store((&newLinkBot{}).outbox(t))
	w.saveSetting(billing.KeyConfig, billing.Config{Enabled: true, AllowNew: true, Balance: billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "card"},
		TrialTariffID: w.matrix.made("tariff"), FreeTariffID: w.matrix.made("tariff")})
	w.plantSettings()
	w.plantKeys()
	w.exec(`UPDATE addon_grants_v3 SET events = $1::TEXT[]`, "{"+strings.Join(slices.Collect(maps.Keys(spec.EventTypes)), ",")+"}")
	if err := v3store.StartEventCursor(t.Context(), w.st.Q, v3IID, w.now()); err != nil {
		t.Fatal(err)
	}
	return w
}

// plantSettings puts the secrets of the panel's settings.
func (w *plantedWorld) plantSettings() {
	w.t.Helper()
	w.saveSetting(tgate.KeyToken, plantedBotToken)
	w.saveSetting(tgate.KeyInfraAdminChat, int64(plantedAdminChat))
	w.saveSetting(settings.KeyAdminPath, plantedAdminPath)
	w.saveSetting(infraalerts.KeyDiscord, infraalerts.Discord{URL: plantedDiscord})
	maps.Copy(w.secrets, map[string]string{"the bot's token": "AAplanted", "the admin path": plantedAdminPath, "the Discord webhook": "planted-webhook",
		"the chat of the alerts": fmt.Sprint(int64(plantedAdminChat)), "a note": plantedNote, "a contact": plantedContact, "a provider's payload": plantedPayload,
		"a link to pay": plantedPayURL, "the state before a payment": plantedRevert, "a screenshot": plantedPhoto,
		"the servers of a group": plantedClientHost, "a field for the admin alone": plantedField})
	w.create("/api/v1/routing/outbounds", map[string]any{"name": "Proxy", "type": "socks5", "server": "proxy.example.com", "port": 1080,
		"config": map[string]any{"username": "u"}, "secret": answersProxyPass, "enabled": true})
	w.create("/api/v1/custom-fields", map[string]any{"key": "inner", "label": "Inner", "kind": "text", "scope": "user", "class": "admin"})
	group := fmt.Sprintf(`{"name": "Planted", "appearance": {"addresses": [{"inbound_id": %d, "address": %q}]}}`, w.inbound, plantedClientHost)
	expect(w.t, "the servers of the group", w.admin(http.MethodPatch, fmt.Sprintf("/api/v1/groups/%d", w.group), group), http.StatusOK, "")
}

// plantKeys saves a key of an adapter of payments, and one of the addon itself, which get-addon-secret
// alone may give it.
func (w *plantedWorld) plantKeys() {
	w.t.Helper()
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT 'yookassa', 'getmikan/yookassa', publisher_fp, 'official', 3, version, digest, manifest_sha256, 'catalog', 'running', 1, 1 FROM addon_installs WHERE iid = $1`, v3IID)
	admin := w.count(`SELECT min(id) FROM admins`)
	for iid, value := range map[string]string{"yookassa": plantedProviderKey, v3IID: plantedOwnKey} {
		if err := w.st.Tx(w.t.Context(), func(q *db.Queries) error {
			return w.v3World.secrets.Put(w.t.Context(), q, iid, map[string]string{"secret_key": value}, nil, admin)
		}); err != nil {
			w.t.Fatal(err)
		}
	}
	w.secrets["the key of a provider"], w.secrets["a key of the addon"] = plantedProviderKey, plantedOwnKey
}

// plant puts the secrets into every row there is now: what a call makes for itself has them too.
func (w *plantedWorld) plant() {
	w.t.Helper()
	w.exec(`UPDATE users SET note = $1, contact = $2`, plantedNote, plantedContact)
	w.exec(`INSERT INTO user_field_values (user_id, field_id, value) SELECT u.id, f.id, $1 FROM users u, custom_fields f WHERE f.key = 'inner' ON CONFLICT DO NOTHING`, plantedField)
	w.exec(`UPDATE payments SET payload = $1::TEXT || id, pay_url = $2, revert = $3`, plantedPayload, plantedPayURL, plantedRevert)
	w.exec(`UPDATE topups SET photo = $1 WHERE status = 'pending'`, plantedPhoto)
	w.exec(`UPDATE traffic_grants SET note = $1`, plantedNote)
	w.exec(`UPDATE user_templates SET note = $1`, plantedNote)
	// What the admin writes of a change of the balance is for the subscriber: the account's history has it.
	w.exec(`UPDATE balance_ops SET note = 'a gift'`)
}

// planted fails for a secret that lies nowhere in the database: whatever the answers showed, none would
// hold it.
func (w *plantedWorld) planted() {
	w.t.Helper()
	var kept strings.Builder
	for _, table := range w.column(`SELECT quote_ident(table_name) FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`) {
		for _, row := range w.column(`SELECT to_jsonb(r)::TEXT FROM ` + table + ` r`) {
			kept.WriteString(row)
		}
	}
	for name, value := range w.secrets {
		if !slices.Contains(atRest, name) && !strings.Contains(kept.String(), value) {
			w.t.Errorf("%s is planted nowhere", name)
		}
	}
}

// happens has the panel do what no call of an addon brings about, for its events: the admin decides on a
// top-up, turns an inbound off and marks a payment refunded, one that was paid is applied and one nobody
// paid runs out.
func (w *plantedWorld) happens() {
	w.t.Helper()
	pay := func(status string, at int64) int64 {
		return w.insertID(`INSERT INTO payments (provider, payload, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at)
			VALUES ('yookassa', $1, $2, 'renew', $3, $4, 'Month', 10000, 'RUB', $5, $6) RETURNING id`, fmt.Sprint(status, at), answersAccount, w.user, w.tariff, status, at)
	}
	refunded := pay(billing.PaymentPaid, w.now().Unix())
	w.plant()
	for path, body := range map[string]string{
		fmt.Sprintf("/api/v1/topups/%d/decide", w.count(`SELECT max(id) FROM topups WHERE status = 'pending'`)): `{"approve": true}`,
		fmt.Sprintf("/api/v1/payments/%d/refunded-by-hand", refunded):                                           "",
	} {
		expect(w.t, path, w.admin(http.MethodPost, path, body), http.StatusOK, "")
	}
	expect(w.t, "the inbound", w.admin(http.MethodPatch, fmt.Sprintf("/api/v1/inbounds/%d", w.inbound), `{"enabled": false}`), http.StatusOK, "")
	pay(billing.PaymentPaid, w.now().Unix()+1)
	pay(billing.PaymentPending, 1)
	w.plant()
	w.billing.Reconcile(w.t.Context())
}

// closed are the values no answer may hold now, by what each is: those planted, and every link, slot's
// key and private key of the panel.
func (w *plantedWorld) closed() map[string]string {
	w.t.Helper()
	closed := maps.Clone(w.secrets)
	for what, query := range map[string]string{"a subscription's token": `SELECT sub_token FROM users`, "a slot's uuid": `SELECT uuid FROM slots WHERE state <> 'free'`,
		"a slot's secret": `SELECT secret FROM slots WHERE state <> 'free'`} {
		for i, value := range w.column(query) {
			closed[fmt.Sprintf("%s (%d)", what, i)] = value
		}
	}
	for i, config := range w.column(`SELECT config FROM inbounds`) {
		if key := realityKey.FindStringSubmatch(config); key != nil {
			closed[fmt.Sprintf("a REALITY key (%d)", i)] = key[1]
		}
	}
	return closed
}

// column is what query selects.
func (w *plantedWorld) column(query string) []string {
	w.t.Helper()
	rows, err := w.st.DB.QueryContext(w.t.Context(), query)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, value)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// holdsNone fails for text with a closed value in it.
func (w *plantedWorld) holdsNone(t *testing.T, what, text string) {
	t.Helper()
	for name, value := range w.closed() {
		if value != "" && strings.Contains(text, value) {
			t.Errorf("%s holds %s: %.2000s", what, name, text)
		}
	}
}

// interact is a live interaction of the addon with the account tgID, who is a contact of it: the handle.
func (w *plantedWorld) interact(tgID int64) string {
	w.t.Helper()
	handles, err := v3store.NewHandles(w.st.Q).Of(w.t.Context(), v3IID, []int64{tgID})
	if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`DELETE FROM addon_interactions`)
	w.exec(`INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES ($1, $2, $3, $4, 'bot', 1, $5)`,
		secure.SHA256Hex(shopItx), v3IID, handles[tgID], tgID, w.now().Add(time.Hour).Unix())
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, $2, $3, $3) ON CONFLICT (iid, tg_id) DO UPDATE SET last_at = $3`, v3IID, tgID, w.now().Unix())
	return handles[tgID]
}

// The widest community addon there is finds none of what is planted in the fields closed to it, whatever
// it calls and whatever event it gets (§9.1, §15). It makes every call its grant opens: each change of
// testdata/action_calls.json, and each read of an object of the world.
func TestPlantedSecretsReachNoAddon(t *testing.T) {
	t.Parallel()
	w := newPlantedWorld(t)
	run := map[string]bool{}
	for _, c := range loadActionCalls(t) {
		if body, own := addonBodies[c.name()]; c.refused() || !w.opens(c.Op) || own && body == "" {
			continue
		}
		run[c.Op] = true
		t.Run(c.name(), func(t *testing.T) { w.changes(t, c) })
	}
	shown := map[string]bool{}
	ops := operationsOf(w.panel)
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		if run[id] || !w.opens(id) {
			continue
		}
		mark := mustMark(t, id)
		if mark.Scope == "" && (mark.Method != http.MethodGet || strings.Contains(mark.Path, "{")) {
			continue // the addon's own store, its keys and its inbox, polled below
		}
		t.Run(id, func(t *testing.T) { w.reads(t, ops[id], shown) })
	}
	for name := range w.secrets {
		if hidden := slices.Contains(shownElsewhere, name); shown[name] == hidden {
			t.Errorf("the admin's answers to the same reads hold %s: %t, want %t", name, shown[name], !hidden)
		}
	}
	w.planted()
	w.happens()
	w.events(t)
}

// opens: a community addon may be given the operation id.
func (w *plantedWorld) opens(id string) bool {
	mark := mustMark(w.t, id)
	return mark.Never == "" && (mark.Scope == "" || slices.Contains(spec.Scopes[mark.Scope].Tiers, spec.TierCommunity))
}

// ready gives the addon its grant and a live token, plants the secrets anew and has it own every
// subscription and sell every tariff there is now.
func (w *plantedWorld) ready() {
	w.t.Helper()
	w.plant()
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source) SELECT $1, 'user', id::TEXT, 'own' FROM users ON CONFLICT DO NOTHING`, v3IID)
	w.exec(`UPDATE promo_codes SET max_uses = 100 WHERE max_uses IS NULL`) // no addon turns on a code without an end
	w.exec(`UPDATE users SET speed_limit = 50`)                            // a boost has something to add to
	perms := widestGrant(spec.TierCommunity)
	create := perms[scopeUsersCreate]
	create.Lists = map[string][]int64{budgetTariffs: w.matrix.fixturesOf(w.t, nil).ids(`SELECT id FROM tariffs`)}
	perms[scopeUsersCreate] = create
	w.grant(perms, nil)
	w.clock.Add(60) // the sessions of one minute are bounded
	w.token = w.session(v3Peer, v3Bootstrap(1))
}

// changes makes the call c of the table.
func (w *plantedWorld) changes(t *testing.T, c actionCall) {
	f := w.matrix.fixturesOf(t, nil)
	mark := mustMark(t, c.Op)
	path, body := f.path(mark.Path, c.Path), ""
	if own, ok := addonBodies[c.name()]; ok {
		body = own
	} else if c.Body != nil {
		raw, err := json.Marshal(f.fill(c.Body))
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
	}
	var headers []string
	if f.made["account"] != nil {
		w.interact(w.matrix.fixtures.interaction.TgID)
	}
	if mark.Interaction {
		headers = []string{v3auth.InteractionHeader, shopItx}
	}
	w.ready()
	got := w.addon(mark.Method, path, body, headers...)
	if got.status != c.Status {
		t.Errorf("%d %s, want %d", got.status, got.body, c.Status)
	}
	w.holdsNone(t, "the answer", got.body)
}

// readBodies are the reads that take a body, and the changes of an account that go without a key.
func (w *plantedWorld) readBodies() map[string]string {
	return map[string]string{
		"telegram-preview":    `{"text": "**hello**"}`,
		"batch-get-users":     fmt.Sprintf(`{"ids": [%d]}`, w.user),
		"set-account-menu":    fmt.Sprintf(`{"message_id": %d}`, plantedMenu),
		"set-account-current": askLink(w.user),
	}
}

// reads makes the read op of each object of the world, and notes in shown what the admin's own answer
// to it holds.
func (w *plantedWorld) reads(t *testing.T, op *huma.Operation, shown map[string]bool) {
	mark := mustMark(t, op.OperationID)
	account := w.interact(answersAccount)
	w.exec(`INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) VALUES ($1, $2, $3, 'own', $4) ON CONFLICT DO NOTHING`, v3IID, answersAccount, plantedMenu, w.now().Unix())
	objects := map[string][]any{"/api/v1/users/": {w.user}, "/api/v1/nodes/": {v3Node, w.far}, "/api/v1/balances/": {answersAccount}, "/api/v1/accounts/": {account}}
	prefix, _, takesObject := strings.Cut(op.Path, "{")
	ids := objects[prefix]
	if !takesObject {
		ids = []any{""}
	}
	if len(ids) == 0 {
		t.Fatalf("the world has no object for %s", op.Path)
	}
	w.ready()
	var headers []string
	if mark.Interaction {
		headers = []string{v3auth.InteractionHeader, shopItx}
	}
	for _, id := range ids {
		path := at(op.Path, id)
		if op.OperationID == "get-account" {
			path += "?expand=subscriptions,offers,balance,membership,devices,pools"
		}
		got := w.addon(op.Method, path, w.readBodies()[op.OperationID], headers...)
		if got.status < http.StatusOK || got.status >= http.StatusMultipleChoices {
			t.Errorf("%s: %d %s", path, got.status, got.body)
		}
		w.holdsNone(t, "the answer to "+path, got.body)
		if mark.AddonOnly {
			continue
		}
		admins := w.admin(op.Method, path, w.readBodies()[op.OperationID]).body
		for name, value := range w.secrets {
			shown[name] = shown[name] || strings.Contains(admins, value)
		}
	}
}

// events polls everything that has happened since: each event as the addon gets it. A type of the contract
// that has not happened fails, for nothing is known of what it holds.
func (w *plantedWorld) events(t *testing.T) {
	seen := map[string]bool{}
	for {
		w.ready()
		got, items := w.poll(pollEvents)
		expect(t, "the poll", got, http.StatusOK, "")
		if len(items) == 0 {
			break
		}
		w.holdsNone(t, "the events", got.body)
		for _, item := range items {
			var event struct{ Type string }
			if err := json.Unmarshal(item.Body, &event); err != nil {
				t.Fatal(err)
			}
			seen[event.Type] = true
		}
		expect(t, "the ack", w.addon(http.MethodPost, addonInboxPath+"/ack", fmt.Sprintf(`{"lane": "events", "upto": %s}`, items[len(items)-1].ID)), http.StatusOK, "")
	}
	for _, typ := range slices.Sorted(maps.Keys(spec.EventTypes)) {
		if untold := slices.Contains(untoldEvents, typ); seen[typ] == untold {
			t.Errorf("the addon got %s: %t, want %t", typ, seen[typ], !untold)
		}
	}
}
