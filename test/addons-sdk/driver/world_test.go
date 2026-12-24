//go:build linux && addonssdk

// Package driver holds the checks of the stand of the SDKs (spec §19, step 8): the examples, the relay
// and the bots of the documentation at work with a real panel, host and egress proxy. run.sh makes the
// server and says where everything is. The driver is the admin (test/addons-net/panelapi), the
// subscribers, whom the fake Telegram plays (test/fakes/cmd/telegram), and whoever reads the journals.
//
// The tests of a file go in its order: the first of them installs the addon, and the later ones find it.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"mikan/test/addons-net/panelapi"
)

const (
	// patience is how long a test waits for what is to come at once, and startWait for an addon that
	// starts: the host waits a minute for its handshake alone.
	patience  = 40 * time.Second
	startWait = 3 * time.Minute
	lookEvery = 100 * time.Millisecond

	stars    = 150
	termDays = 30
)

// botToken is the service's own, which no addon may see: made here, as the fake takes any.
var botToken = "700000001:" + strings.Repeat("Stand", 7)

// stand is the server the checks run on, by the variables of run.sh.
type stand struct {
	lang, dir string
	owner     uint32 // whom the processes of the admin's run as
	root      string // of the installation, /opt/mikan
	programs  string // of the network stand: probe
	zone      string
	internet  string // the address of the stand's internet
	panel     *panelapi.Client
	telegram  string // the control of the fake
	tariff    int64
	// journals are those of the containers that are gone.
	journals []string
}

var here stand

func TestMain(m *testing.M) {
	flag.Parse()
	if err := setUp(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "the stand:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func setUp(ctx context.Context) error {
	owner, err := strconv.ParseUint(os.Getenv("SDKSTAND_OWNER"), 10, 32)
	site, there := panelapi.FromEnv()
	if err != nil || !there {
		return errors.New("run it by run.sh")
	}
	here = stand{lang: os.Getenv("SDKSTAND_LANG"), dir: os.Getenv("SDKSTAND_DIR"), owner: uint32(owner), root: os.Getenv("NETSTAND_ROOT"),
		programs: os.Getenv("NETSTAND_PROGRAMS"), zone: os.Getenv("NETSTAND_ZONE"), internet: os.Getenv("NETSTAND_INTERNET"), telegram: os.Getenv("SDKSTAND_TELEGRAM")}
	// The panel has only just started again.
	if !until(patience, func() bool { here.panel, err = panelapi.Login(ctx, site); return err == nil }) {
		return err
	}
	for _, step := range []func(context.Context) error{connectBot, openShop, openStaffChat} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func connectBot(ctx context.Context) error {
	if err := here.panel.Call(ctx, http.MethodPatch, "/api/v1/telegram", map[string]any{"token": botToken, "enabled": true}, nil); err != nil {
		return err
	}
	var bot struct {
		Running bool   `json:"running"`
		Error   string `json:"error"`
	}
	var err error
	if !until(patience, func() bool {
		err = here.panel.Call(ctx, http.MethodGet, "/api/v1/telegram", nil, &bot)
		return err == nil && bot.Running
	}) {
		return fmt.Errorf("the service's bot does not run: %q, %w", bot.Error, err)
	}
	return nil
}

// openShop sells a tariff for Stars.
func openShop(ctx context.Context) error {
	var tariff struct {
		ID int64 `json:"id"`
	}
	err := here.panel.Call(ctx, http.MethodPost, "/api/v1/tariffs", map[string]any{"name": "Stand", "duration_days": termDays,
		"reset_strategy": "none", "price_stars": stars, "on_sale": true}, &tariff)
	here.tariff = tariff.ID
	if err != nil {
		return err
	}
	return here.panel.Call(ctx, http.MethodPatch, "/api/v1/payments/settings", map[string]any{"enabled": true, "stars": true, "allow_new": true}, nil)
}

// The chat of the staff is a group of the admin's own: the panel grants no other to an addon.
const (
	adminChat = 4001
	staffChat = -1004001
)

func openStaffChat(ctx context.Context) error {
	var link struct {
		URL string `json:"url"`
	}
	if err := here.panel.Call(ctx, http.MethodPost, "/api/v1/telegram/infrastructure/connect", nil, &link); err != nil {
		return err
	}
	_, code, _ := strings.Cut(link.URL, "?start=")
	if err := toTelegram(ctx, "push", map[string]any{"from": adminChat, "name": "Admin", "text": "/start " + code}, nil); err != nil {
		return err
	}
	if err := toTelegram(ctx, "chat", map[string]any{"id": staffChat, "kind": "supergroup", "title": "Staff", "bot": "administrator",
		"members": map[string]any{strconv.Itoa(adminChat): map[string]any{"status": "creator"}}}, nil); err != nil {
		return err
	}
	var bot struct {
		AdminChatSet bool `json:"admin_chat_set"`
	}
	var err error
	if !until(patience, func() bool {
		err = here.panel.Call(ctx, http.MethodGet, "/api/v1/telegram", nil, &bot)
		return err == nil && bot.AdminChatSet
	}) {
		return fmt.Errorf("the panel does not know the admin's chat: %w", err)
	}
	return nil
}

// until asks done again and again; false: not in limit.
func until(limit time.Duration, done func() bool) bool {
	for end := time.Now().Add(limit); !done(); time.Sleep(lookEvery) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

func (s *stand) call(t *testing.T, method, path string, in, out any) {
	t.Helper()
	if err := s.panel.Call(t.Context(), method, path, in, out); err != nil {
		t.Fatal(err)
	}
}

// addonPath is where the panel has the installation, and what of it.
func addonPath(iid, what string) string { return panelapi.InstallsPath + "/" + iid + what }

// card is what the checks look at of an installation, past panelapi.Card.
type card struct {
	panelapi.Card
	PublisherFP string `json:"publisher_fp"`
	Holder      bool   `json:"holder"`
	Grant       struct {
		Rev    int64 `json:"rev"`
		Scopes []struct {
			Scope string `json:"scope"`
			Given bool   `json:"given"`
		} `json:"scopes"`
	} `json:"grant"`
	Health struct {
		SDK       string    `json:"sdk"`
		SessionAt time.Time `json:"session_at"`
	} `json:"health"`
}

func (c card) has(scope string) bool {
	return slices.ContainsFunc(c.Grant.Scopes, func(s struct {
		Scope string `json:"scope"`
		Given bool   `json:"given"`
	}) bool {
		return s.Scope == scope && s.Given
	})
}

func cardOf(t *testing.T, iid string) card {
	t.Helper()
	var c card
	here.call(t, http.MethodGet, addonPath(iid, ""), nil, &c)
	return c
}

// awaitRunning waits until the addon works and nothing is wrong with it.
func awaitRunning(t *testing.T, iid string) card {
	t.Helper()
	var c card
	if !until(startWait, func() bool { c = cardOf(t, iid); return c.State == "running" }) {
		t.Fatalf("%s is %s (%s)", iid, c.State, c.StateReason)
	}
	return c
}

// awaitSession waits until the addon works in a session it has begun since before.
func awaitSession(t *testing.T, iid string, before card) {
	t.Helper()
	var c card
	if !until(startWait, func() bool {
		c = cardOf(t, iid)
		return c.State == "running" && c.Health.SessionAt.After(before.Health.SessionAt)
	}) {
		t.Fatalf("%s is %s (%s) in its session of %v", iid, c.State, c.StateReason, c.Health.SessionAt)
	}
}

// built has the host make the image of a directory, and gives the manifest to install it by.
func built(t *testing.T, name, ref string) string {
	t.Helper()
	run(t, "mikan", "addon", "build", filepath.Join(here.dir, name))
	var list struct {
		Builds []struct {
			Ref      string `json:"ref"`
			Manifest string `json:"manifest"`
		} `json:"builds"`
	}
	var manifest string
	if !until(patience, func() bool {
		here.call(t, http.MethodGet, addonPath("builds", ""), nil, &list)
		for _, b := range list.Builds {
			if b.Ref == ref {
				manifest = b.Manifest // the newest is the first
				break
			}
		}
		return manifest != ""
	}) {
		t.Fatalf("the panel has no build of %s: %+v", ref, list)
	}
	return manifest
}

func approve(t *testing.T, a panelapi.Approval) (iid string) {
	t.Helper()
	got, err := here.panel.Approve(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	return got.IID
}

func fileOf(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(here.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func command(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := command(name, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func containerOf(iid string) string { return "mikan-addon-" + iid }

// keepJournal takes the journal of a container that is about to be made anew.
func keepJournal(t *testing.T, iid string) {
	t.Helper()
	here.journals = append(here.journals, run(t, "docker", "logs", containerOf(iid)))
}

// credentials has the host give an installation that is a process its files and addresses, as own-bot.mdx
// has them: the variables of the process.
func credentials(t *testing.T, iid string) map[string]string {
	t.Helper()
	var told string
	// The host has yet to hear of an installation that was approved just now.
	var err error
	if !until(patience, func() bool {
		told, err = command("mikan", "addon", "credentials", iid, "--owner", strconv.FormatUint(uint64(here.owner), 10))
		return err == nil
	}) {
		t.Fatal(err)
	}
	env := map[string]string{}
	for line := range strings.Lines(told) {
		line = strings.TrimSpace(line)
		name, value, is := strings.Cut(line, "=")
		switch {
		case is:
			env[name] = value
		case strings.HasSuffix(line, "/bootstrap"):
			env["MIKAN_BOOTSTRAP_FILE"] = line
		case strings.HasSuffix(line, "/bot_token"):
			env["MIKAN_BOT_TOKEN_FILE"] = line
		}
	}
	needed := []string{"MIKAN_API", "MIKAN_BOOTSTRAP_FILE"}
	if cardOf(t, iid).Holder {
		needed = append(needed, "MIKAN_BOT_API", "MIKAN_BOT_TOKEN_FILE")
	}
	for _, name := range needed {
		if env[name] == "" {
			t.Fatalf("mikan addon credentials does not tell %s:\n%s", name, told)
		}
	}
	return env
}

// journal is what a program says, which a test may read while it runs.
type journal struct {
	mu   sync.Mutex
	said strings.Builder
}

func (j *journal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.said.Write(p)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.said.String()
}

// program is one begin has started.
type program struct {
	cmd  *exec.Cmd
	said *journal
	over chan struct{} // closed once it has ended
}

// ends waits until the program ends by itself, and gives its exit code.
func (p *program) ends(t *testing.T) int {
	t.Helper()
	select {
	case <-p.over:
	case <-time.After(startWait):
		t.Fatal("the program goes on")
	}
	return p.cmd.ProcessState.ExitCode()
}

// stop has the program end as the host ends a container, with its time to finish.
func (p *program) stop() {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	over := time.AfterFunc(15*time.Second, func() { _ = p.cmd.Process.Kill() })
	defer over.Stop()
	<-p.over
}

// begin runs a program of the stand as the admin's own user, until the test is over at the latest.
func begin(t *testing.T, env map[string]string, dir, name string, args ...string) *program {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = filepath.Join(here.dir, dir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cmd.Dir, "PYTHONUNBUFFERED=1"}
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	p := &program{cmd: cmd, said: &journal{}, over: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = p.said, p.said
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: here.owner, Gid: here.owner}}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(p.over)
		_ = cmd.Wait() // a bot told to end has an exit code of its own
	}()
	t.Cleanup(func() {
		p.stop()
		here.journals = append(here.journals, p.said.String())
		if t.Failed() {
			t.Logf("%s said:\n%s", name, p.said)
		}
	})
	return p
}

// secret is the form of every credential of an addon and of the admin's API.
var secret = regexp.MustCompile(`\b(mab|mat|mk)_[A-Za-z0-9_-]{16,}|\bmbt_[A-Za-z0-9_-]{16,}`)

// Whatever the tests before have come to, no journal has a credential in it, and the bot has called
// nothing Telegram does not have.
func TestJournalsHaveNoSecrets(t *testing.T) {
	texts := slices.Clone(here.journals)
	for _, name := range strings.Fields(run(t, "docker", "ps", "-a", "--filter", "label=mikan.iid", "--format", "{{.Names}}")) {
		texts = append(texts, run(t, "docker", "logs", name))
	}
	if len(texts) == 0 {
		t.Fatal("no addon has a journal: nothing is known of them")
	}
	for _, text := range append(texts, run(t, "docker", "compose", "--project-directory", here.root, "logs", "--no-color", "panel")) {
		for line := range strings.Lines(text) {
			if secret.MatchString(line) || strings.Contains(line, botToken) {
				t.Errorf("a credential in a journal, in the line that begins with %.40q", line)
			}
		}
	}
	for _, sub := range subTokens {
		for _, text := range texts {
			if strings.Contains(text, sub) {
				t.Error("the journal of an addon has the address of a subscription in it")
			}
		}
	}
	if _, unknown := madeCalls(t, 0); len(unknown) != 0 {
		t.Errorf("the bot has called %q, which Telegram does not have", unknown)
	}
}

func readJSON(t *testing.T, raw []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("%v in %.200s", err, raw)
	}
}
