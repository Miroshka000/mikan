package botpanel

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/panel/tgbot"
	"mikan/internal/tgapi"
)

// What the snapshots must have is read from the bot's own code, so a command, a text or a
// refusal added to the bot fails here until a scenario shows it.

// grammar are the commands of callback_data, the main menu's m included: the buttons under the
// messages the bot has sent already keep them.
const grammar = "m s d dc du c r p w u xu rm rd rl rn gc fp b tn pn t py tr tp x xk xp e ep bl bt ba bx ta tx"

// wordTable is a table of the bot's words in one language: a variable in a file.
type wordTable struct{ file, name string }

var wordTables = map[string][]wordTable{
	"ru": {{"../../bottext/words_ru.go", "ru"}, {"../model/texts.go", "ruTexts"}},
	"en": {{"../../bottext/words_en.go", "en"}, {"../model/texts.go", "enTexts"}},
}

// otherWords are the words this bot does not say: the panel's own answers to its questions
// (addons/bot/ask), and those of the bot of 3.x (internal/telegrambot).
var otherWords = []string{
	"CopyLink", "RemoveAsked", "RemoveKept", "TopupPhotoUsed", "TryAgain", "PayUnknown",
	"BalanceAsk", "BalanceAskFor", "BalanceYes", "BalanceKept", "BalancePriceChanged", "BalanceShort", "BalanceRefused",
}

func TestScreensCover(t *testing.T) {
	commands := commandsOf(t, "../tgbot")
	commands["m"] = true // the default of the switch
	if got, want := slices.Sorted(maps.Keys(commands)), slices.Sorted(slices.Values(strings.Fields(grammar))); !slices.Equal(got, want) {
		t.Fatalf("the bot's commands are not the grammar's:\n got %v\nwant %v", got, want)
	}
	for _, lang := range []string{"ru", "en"} {
		t.Run(lang, func(t *testing.T) {
			steps := readScreens(t, lang)
			coverCommands(t, steps, commands)
			coverWords(t, lang, steps)
			coverRefusals(t, steps)
			coverEvents(t, steps)
		})
	}
}

// readScreens reads the snapshots of a language, which are those of the scenarios and no others.
func readScreens(t *testing.T, lang string) []screenStep {
	t.Helper()
	var want []string
	for _, sc := range scenarios() {
		want = append(want, sc.Name+".json")
	}
	slices.Sort(want)
	files, err := os.ReadDir(filepath.Join(screensDir, lang))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var steps []screenStep
	for _, f := range files {
		got = append(got, f.Name())
		raw, err := os.ReadFile(filepath.Join(screensDir, lang, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var sc scenario
		if err := json.Unmarshal(raw, &sc); err != nil {
			t.Fatalf("%s: %v", f.Name(), err)
		}
		steps = append(steps, sc.Steps...)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the snapshots are not the scenarios':\n got %v\nwant %v", got, want)
	}
	return steps
}

func coverCommands(t *testing.T, steps []screenStep, commands map[string]bool) {
	t.Helper()
	pressed := map[string]bool{}
	for _, st := range steps {
		cmd, _, _ := strings.Cut(st.In.Press, ":")
		pressed[cmd] = true
		for _, c := range st.Calls {
			for _, b := range slices.Concat(c.Keyboard...) {
				data, isPress := b["callback_data"].(string)
				if cmd, _, _ := strings.Cut(data, ":"); isPress && !commands[cmd] {
					t.Errorf("step %q shows the button %s, which the bot does not take", st.Name, data)
				}
			}
		}
	}
	for cmd := range commands {
		if !pressed[cmd] {
			t.Errorf("no step presses %s", cmd)
		}
	}
}

// parsed is a Go file of the panel.
func parsed(t *testing.T, path string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// literal is the value of a string literal; false for anything else.
func literal(e ast.Expr) (string, bool) {
	l, ok := e.(*ast.BasicLit)
	if !ok || l.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(l.Value)
	return s, err == nil
}

// commandsOf are the commands the code of dir tells apart: the strings that cmd is switched on
// or compared with.
func commandsOf(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	isCmd := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "cmd" }
	out := map[string]bool{}
	add := func(e ast.Expr) {
		if s, ok := literal(e); ok {
			out[s] = true
		}
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		ast.Inspect(parsed(t, path), func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BinaryExpr:
				if isCmd(n.X) {
					add(n.Y)
				}
			case *ast.SwitchStmt:
				if n.Tag == nil || !isCmd(n.Tag) {
					return true
				}
				for _, clause := range n.Body.List {
					for _, e := range clause.(*ast.CaseClause).List {
						add(e)
					}
				}
			}
			return true
		})
	}
	return out
}

// variable is the value a file gives a package variable.
func variable(t *testing.T, path, name string) ast.Expr {
	t.Helper()
	for _, d := range parsed(t, path).Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range g.Specs {
			v, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, id := range v.Names {
				if id.Name == name && i < len(v.Values) {
					return v.Values[i]
				}
			}
		}
	}
	t.Fatalf("%s has no variable %s", path, name)
	return nil
}

// wordsOf are the texts of a table by their fields; a field of several has them numbered.
func wordsOf(t *testing.T, path, name string) map[string]string {
	t.Helper()
	out := map[string]string{}
	table, ok := variable(t, path, name).(*ast.CompositeLit)
	if !ok {
		t.Fatalf("%s: %s is no table", path, name)
	}
	for _, e := range table.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			t.Fatalf("%s: %s has a field without a name", path, name)
		}
		field := kv.Key.(*ast.Ident).Name
		if s, ok := literal(kv.Value); ok {
			out[field] = s
			continue
		}
		list, ok := kv.Value.(*ast.CompositeLit)
		if !ok {
			t.Fatalf("%s: %s.%s is no text", path, name, field)
		}
		for i, e := range list.Elts {
			if s, ok := literal(e); ok {
				out[field+strconv.Itoa(i+1)] = s
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s: %s is empty", path, name)
	}
	return out
}

// hole is where a text has a value: a verb of fmt or a variable of the admin's texts.
var hole = regexp.MustCompile(`%[sd]|\{[a-z_0-9]+\}`)

// shownAs matches a text with anything in its holes, on its own words: as they are in the
// message, or as they read in it.
func shownAs(text string) *regexp.Regexp {
	var b strings.Builder
	text = strings.ReplaceAll(text, "`", "") // the markdown of the admin's texts
	last := 0
	for _, h := range hole.FindAllStringIndex(text, -1) {
		b.WriteString(regexp.QuoteMeta(text[last:h[0]]) + `(?s:.*?)`)
		last = h[1]
	}
	b.WriteString(regexp.QuoteMeta(text[last:]))
	return regexp.MustCompile(b.String())
}

// coverWords: every text of the bot is in some snapshot, and so is each of the admin's.
func coverWords(t *testing.T, lang string, steps []screenStep) {
	t.Helper()
	var shown strings.Builder // everything a subscriber reads, a line end between two texts
	add := func(s string) { shown.WriteString(s + "\n") }
	for _, st := range steps {
		for _, c := range st.Calls {
			add(c.Text)
			add(tgapi.PlainText(c.Text))
			for _, b := range slices.Concat(c.Keyboard...) {
				label, _ := b["text"].(string)
				add(label)
			}
			for _, v := range c.Other {
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				add(html.UnescapeString(string(raw)))
			}
		}
	}
	for _, table := range wordTables[lang] {
		for field, text := range wordsOf(t, table.file, table.name) {
			if slices.Contains(otherWords, field) || strings.TrimSpace(hole.ReplaceAllString(text, "")) == "" {
				continue // another's, or no words of its own
			}
			if !shownAs(text).MatchString(shown.String()) {
				t.Errorf("no snapshot shows %s of %s: %q", field, table.file, text)
			}
		}
	}
	for _, name := range textNames() {
		if !strings.Contains(shown.String(), adminText(name)) {
			t.Errorf("no snapshot shows the admin's %s", name)
		}
	}
}

// textNames are the texts an admin may write, by their names in the settings.
func textNames() []string {
	var out []string
	for f := range reflect.TypeFor[bottext.Texts]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		out = append(out, name)
	}
	return out
}

// refusalCodes are the refusals of a purchase as they cross to the bot: every error of
// model's table of them, a promo code's, and no way to pay.
func refusalCodes() []string {
	var out []string
	for _, code := range rpcCodes {
		if _, known := model.Refusal(model.ErrorOf(code)); known {
			out = append(out, code)
		}
	}
	return out
}

// rpcCodes are the codes an error crosses to the bot with; TestScreensCover holds the refusals
// among them to model's own table.
var rpcCodes = []string{"free_active", "free_channel", "free_off", "not_for_sale", "not_yours", "too_many", "too_many_subs", "trial_off", "trial_used",
	"balance_off", "balance_low", "topup_amount", "topup_many", "topup_none", "new_off", "trial_paid", "devices_unlimited", "devices_max", "topup_gone",
	"topup_currency", "provider_off", "promo_unavailable"}

// coverRefusals: every refusal of model's table is told in some snapshot.
func coverRefusals(t *testing.T, steps []screenStep) {
	t.Helper()
	const file = "../model/errors.go"
	table, ok := variable(t, file, "refusals").(*ast.CompositeLit)
	if !ok || len(table.Elts) == 0 {
		t.Fatalf("%s: no table of refusals", file)
	}
	told := map[string]bool{} // by the error's text
	for _, st := range steps {
		if st.Given == nil {
			continue
		}
		for method, code := range st.Given.Refuse {
			if err := model.ErrorOf(code); err != nil && strings.HasPrefix(method, "Shop.") {
				told[err.Error()] = true
			}
		}
	}
	for _, e := range table.Elts {
		call, ok := variable(t, file, e.(*ast.Ident).Name).(*ast.CallExpr)
		if !ok {
			t.Fatalf("%s: %v is made otherwise", file, e)
		}
		text, _ := literal(call.Args[0])
		if !told[text] {
			t.Errorf("no snapshot tells the refusal %q", text)
		}
	}
}

// coverEvents: every event the bot takes from the panel's feed.
func coverEvents(t *testing.T, steps []screenStep) {
	t.Helper()
	told := map[string]bool{}
	for _, st := range steps {
		for _, typ := range st.Told {
			told[typ] = true
		}
	}
	for _, typ := range tgbot.EventTypes {
		if !told[typ] {
			t.Errorf("no snapshot has the event %s", typ)
		}
	}
}
