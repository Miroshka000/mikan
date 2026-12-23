package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

// The notice says why the panel cannot read the secrets, of which addons and what to do, in the
// bot's language; a long list of addons is cut.
func TestAddonSecretsText(t *testing.T) {
	two := map[string]int64{"sms": 1, "crm": 2}
	for _, c := range []struct {
		name, lang string
		hasKey     bool
		unreadable map[string]int64
		want       string
	}{
		{"another key", "ru", true, two, "🔑 <b>Секреты аддонов нужно ввести заново</b>\n" +
			"Они зашифрованы другим ключом: так бывает после восстановления из копии в Telegram и после переезда без каталога secrets.\n" +
			"Секретов: 3. Аддоны, которые пока работают без них: crm, sms.\nВведите секреты в настройках этих аддонов."},
		{"no key", "ru", false, two, "🔑 <b>Секреты аддонов недоступны</b>\n" +
			"У панели нет ключа, которым она их шифрует: файла secrets/addon_master_key на сервере.\n" +
			"Секретов: 3. Аддоны, которые пока работают без них: crm, sms.\n" +
			"Верните этот файл из копии сервера. Если копии нет, обновите mikan на сервере и введите секреты заново."},
		{"no key and no secrets", "ru", false, nil, "🔑 <b>Секреты аддонов недоступны</b>\n" +
			"У панели нет ключа, которым она их шифрует: файла secrets/addon_master_key на сервере.\n" +
			"Пока его нет, секрет в настройках аддона не сохранить. Обновите mikan на сервере."},
		{"another key", "en", true, two, "🔑 <b>Enter the addons' secrets again</b>\n" +
			"Another key encrypted them, as after a restore from the copy in Telegram or a move without the secrets directory.\n" +
			"Secrets: 3. Addons that work without them for now: crm, sms.\nEnter the secrets in the settings of these addons."},
		{"no key", "en", false, two, "🔑 <b>The addons' secrets are unavailable</b>\n" +
			"The panel has no key to encrypt them with: the file secrets/addon_master_key on the server.\n" +
			"Secrets: 3. Addons that work without them for now: crm, sms.\n" +
			"Bring the file back from a backup of the server. If there is none, update mikan on the server and enter the secrets again."},
		{"no key and no secrets", "en", false, nil, "🔑 <b>The addons' secrets are unavailable</b>\n" +
			"The panel has no key to encrypt them with: the file secrets/addon_master_key on the server.\n" +
			"Without it no secret of an addon's settings can be saved. Update mikan on the server."},
	} {
		if got := addonSecretsText(c.lang, c.hasKey, c.unreadable); got != c.want {
			t.Errorf("%s, %s:\n%s\nwant\n%s", c.name, c.lang, got, c.want)
		}
	}

	many := map[string]int64{}
	for i := range addonsInNotice + 3 {
		many["addon-"+string(rune('a'+i))] = 1
	}
	if got := addonSecretsText("ru", true, many); !strings.Contains(got, "addon-j и ещё 3.") || strings.Contains(got, "addon-k") {
		t.Errorf("a long list:\n%s", got)
	}
	if got := addonSecretsText("en", true, many); !strings.Contains(got, "addon-j and 3 more.") {
		t.Errorf("a long list:\n%s", got)
	}
}

// logLines is the panel's log as it writes it, nothing cut out, for its goroutines and the test.
type logLines struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// newLogger logs into l from the debug level on.
func (l *logLines) newLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// secretsHarness is a panel with addons v3 on and the installations crm and sms, whose alerts'
// queue takes the notices.
type secretsHarness struct {
	*harness
	log logLines
}

// secretValue is the value of every secret the tests enter.
const secretValue = "a-value-to-look-for"

// addonKeys is the keyring of a master key of tests, digits over and over.
func addonKeys(t *testing.T, digits string) *v3secrets.Keyring {
	t.Helper()
	k, err := v3secrets.NewKeyring(strings.Repeat(digits, 64/len(digits)))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// newSecretsHarness starts the panel with the master key of keys, without one for nil.
func newSecretsHarness(t *testing.T, keys *v3secrets.Keyring) *secretsHarness {
	t.Helper()
	h := &secretsHarness{}
	h.harness = newHarness(t, func(o *Options) {
		// Telegram does not answer: the notices wait in the alerts' queue, where the test reads them.
		o.TelegramAPI, o.AddonsV3, o.AddonKeys, o.Log = "http://127.0.0.1:1", true, keys, h.log.newLogger()
	})
	ctx := context.Background()
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(ctx, h.p.Settings, k, v); err != nil {
			t.Fatal(err)
		}
	}
	h.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/any', '1.0.0', 1)`)
	h.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT iid, 'local/' || iid, 'local', 3, '1.0.0', 'sha256:b', sha256, 'local', 'running', 1, 1
		FROM addon_manifests, unnest(ARRAY['crm', 'sms']) AS iid`)
	return h
}

func (h *secretsHarness) exec(query string) {
	h.t.Helper()
	if _, err := h.st.DB.ExecContext(context.Background(), query); err != nil {
		h.t.Fatalf("%s: %v", query, err)
	}
}

// enter keeps the secrets names of iid under keys, as a panel with that master key did.
func (h *secretsHarness) enter(keys *v3secrets.Keyring, iid string, names ...string) {
	h.t.Helper()
	values := map[string]string{}
	for _, name := range names {
		values[name] = secretValue
	}
	s := v3secrets.NewService(keys, v3store.NewSecrets(h.st.Q, h.clock))
	err := h.st.Tx(context.Background(), func(q *db.Queries) error { return s.Put(context.Background(), q, iid, values, nil, 0) })
	if err != nil {
		h.t.Fatal(err)
	}
}

// start is the panel's look at the secrets as it starts, a minute after the last: the notices it
// queued. The queue is empty after it, as when they went out.
func (h *secretsHarness) start() []string {
	h.t.Helper()
	h.advance(time.Minute)
	h.p.checkAddonSecrets(context.Background())
	notices := h.notices()
	h.exec(`DELETE FROM infrastructure_alert_state`)
	return notices
}

// notices are those of the addons' secrets in the alerts' queue.
func (h *secretsHarness) notices() []string {
	h.t.Helper()
	raw, err := h.st.Q.GetInfrastructureAlertState(context.Background(), "monitor")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		h.t.Fatal(err)
	}
	var queue struct {
		Pending []struct{ Key, Text string } `json:"pending"`
	}
	if err := json.Unmarshal([]byte(raw), &queue); err != nil {
		h.t.Fatal(err)
	}
	var notices []string
	for _, d := range queue.Pending {
		if strings.HasPrefix(d.Key, "notice/addon-secrets/") {
			notices = append(notices, d.Text)
		}
	}
	return notices
}

// Run looks at the addons' secrets while addons v3 are on, and runs nothing of theirs while they
// are off.
func TestRunLooksAtTheAddonsSecrets(t *testing.T) {
	h := newSecretsHarness(t, nil)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var running sync.WaitGroup
	running.Go(func() { runAll(ctx, h.p.addonV3Workers...) })
	for deadline := time.Now().Add(10 * time.Second); len(h.notices()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	running.Wait()
	if got := h.notices(); len(got) != 1 {
		t.Errorf("notices of a panel without a master key: %q", got)
	}
	if off := newHarness(t); len(off.p.addonV3Workers) != 0 {
		t.Errorf("%d workers of addons v3 while they are off", len(off.p.addonV3Workers))
	}
}

// A panel started with another master key than the secrets were entered under, as one restored
// from its copy in Telegram, tells the admin once: one notice for all the addons, and none at
// the restarts that follow. Secrets entered again end it, and the next time is told anew. The
// value is in neither the notice nor the log.
func TestStartTellsOnceOfSecretsToEnterAgain(t *testing.T) {
	mine, before := addonKeys(t, "0a"), addonKeys(t, "0b")
	h := newSecretsHarness(t, mine)
	h.enter(before, "crm", "api_key", "hook")
	h.enter(before, "sms", "api_key")
	h.enter(mine, "sms", "sender")

	notices := h.start()
	if len(notices) != 1 || !strings.Contains(notices[0], "Секреты аддонов нужно ввести заново") || !strings.Contains(notices[0], "Секретов: 3. Аддоны, которые пока работают без них: crm, sms.") {
		t.Fatalf("notices of the first start: %q", notices)
	}
	if again := h.start(); len(again) != 0 {
		t.Errorf("told again at the restart: %q", again)
	}
	log := h.log.String()
	if strings.Contains(log, secretValue) || strings.Contains(notices[0], secretValue) {
		t.Error("the value came out")
	}
	if n := strings.Count(log, "secrets the panel cannot read"); n != 2 {
		t.Errorf("%d lines of the log for 2 starts:\n%s", n, log)
	}

	h.enter(mine, "crm", "api_key", "hook")
	h.enter(mine, "sms", "api_key")
	if after := h.start(); len(after) != 0 {
		t.Errorf("told of secrets entered again: %q", after)
	}
	h.enter(before, "crm", "api_key")
	if anew := h.start(); len(anew) != 1 || !strings.Contains(anew[0], "Секретов: 1. Аддоны, которые пока работают без них: crm.") {
		t.Errorf("notices of a second restore: %q", anew)
	}
}

// Without a master key the panel keeps no secret and tells the admin once, whether there are
// secrets it cannot read or none yet. Once it has a key, that the secrets are of another one is
// news of its own.
func TestStartTellsOnceOfNoMasterKey(t *testing.T) {
	h := newSecretsHarness(t, nil)
	err := h.st.Tx(context.Background(), func(q *db.Queries) error {
		return h.p.AddonSecrets.Put(context.Background(), q, "crm", map[string]string{"api_key": secretValue}, nil, 0)
	})
	if !errors.Is(err, v3secrets.ErrUnavailable) {
		t.Errorf("a save without a key: %v", err)
	}
	if notices := h.start(); len(notices) != 1 || !strings.Contains(notices[0], "секрет в настройках аддона не сохранить") {
		t.Fatalf("notices without a key: %q", notices)
	}
	h.enter(addonKeys(t, "0b"), "crm", "api_key")
	if again := h.start(); len(again) != 0 {
		t.Errorf("told again at the restart: %q", again)
	}

	h.p.AddonSecrets = v3secrets.NewService(addonKeys(t, "0a"), v3store.NewSecrets(h.st.Q, h.clock))
	if notices := h.start(); len(notices) != 1 || !strings.Contains(notices[0], "Секреты аддонов нужно ввести заново") {
		t.Errorf("notices with a new key: %q", notices)
	}
	if log := h.log.String(); strings.Contains(log, secretValue) {
		t.Error("the value came out in the log")
	}
}

// A panel whose key fits its secrets tells nothing.
func TestStartWithTheKeyOfTheSecretsTellsNothing(t *testing.T) {
	mine := addonKeys(t, "0a")
	h := newSecretsHarness(t, mine)
	h.enter(mine, "crm", "api_key")
	if notices := h.start(); len(notices) != 0 || strings.Contains(h.log.String(), "secrets") {
		t.Errorf("notices %q, log:\n%s", notices, h.log.String())
	}
}

// The master key comes in the file the installer mounts. A panel without one, or with one that is
// no key, starts all the same, without the secrets: the log says why, and nothing of the key.
func TestLoadAddonKeys(t *testing.T) {
	masterKey := strings.Repeat("0a", 32)
	path := func(content string) string {
		p := filepath.Join(t.TempDir(), "addon_master_key")
		if err := os.WriteFile(p, []byte(content), 0o400); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name, file, keyID, logged string
	}{
		{"the installer's file", path(masterKey + "\n"), addonKeys(t, "0a").KeyID(), ""},
		{"no file named", "", "", "no master key"},
		{"an empty file", path("\n"), "", "no master key"},
		{"half a key", path(masterKey[:32]), "", "64 hex digits"},
		{"a file that is not there", filepath.Join(t.TempDir(), "none"), "", "MIKAN_ADDON_MASTER_KEY_FILE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("MIKAN_ADDON_MASTER_KEY", "")
			t.Setenv("MIKAN_ADDON_MASTER_KEY_FILE", c.file)
			var log logLines
			if got := loadAddonKeys(log.newLogger()).KeyID(); got != c.keyID {
				t.Errorf("key id %q, want %q", got, c.keyID)
			}
			if got := log.String(); (got == "") != (c.logged == "") || !strings.Contains(got, c.logged) || strings.Contains(got, masterKey[:8]) {
				t.Errorf("log %q, want one with %q", got, c.logged)
			}
		})
	}
}
