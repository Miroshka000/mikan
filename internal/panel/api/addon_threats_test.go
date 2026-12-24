package api

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The registry of the threats of the addons: every row of the table of spec §15 with the ways it is tried
// and the test that tries each. The review of the addons goes by it.
const (
	threatsFile   = "testdata/addon_threats.tsv"
	threatsHeader = "threat\tcheck\tfile\ttest"
	checkoutRoot  = "../../.."
)

// threats are what an addon could steal, the first column of the table of spec §15 word for word and in
// its order.
var threats = []string{
	"Данные подписчиков (ПДн)",
	"Ссылки подписок и ключи клиентов",
	"Ключи нод, REALITY, серверные ключи, payload платежей",
	"Токен бота",
	"Ключи платёжных провайдеров",
	"Секреты по ссылке",
	"Токены аддонов, свои и чужие",
	"Учётные данные админа: `mk_`, `ms_`, cookie",
	"Сессия админа",
	"Деньги",
	"Данные и секреты других аддонов",
	"Трафик подписчиков",
	"Аудитория бота",
	"Выданные чаты (`bot:chats`)",
	"Подписка подписчика",
	"Тихое расширение и вредоносное обновление",
	"Тихое расширение через переход на v3",
	"Ключи провайдеров при переходе",
	"Время после взлома",
	"Выход с адресов нод и из внутренней сети",
	"Вывод через сговор аддонов",
}

// attackFiles are the files whose tests are all of attacks: each is in the registry.
var attackFiles = []string{
	"internal/panel/api/addon_threats_cross_test.go",
	"internal/panel/app/addon_bot_attacks_test.go",
	"internal/panel/app/addon_threats_cross_test.go",
}

// threatRow is a line of the registry: a test of the checkout and what it tries of a threat.
type threatRow struct{ threat, check, file, test string }

// readThreats are the lines of the registry past its head.
func readThreats(t *testing.T) []threatRow {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(readThreatFile(t, threatsFile), "\n"), "\n")
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "# ") || lines[1] != threatsHeader {
		t.Fatalf("%s begins with a line of what it is and %q", threatsFile, threatsHeader)
	}
	var rows []threatRow
	for _, line := range lines[2:] {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || slices.ContainsFunc(fields, func(f string) bool { return f == "" || f != strings.TrimSpace(f) }) {
			t.Fatalf("%q is not four fields", line)
		}
		rows = append(rows, threatRow{fields[0], fields[1], fields[2], fields[3]})
	}
	return rows
}

// Every threat has a check, every check a test there is, and every test of an attack a line: whoever
// renames a test or takes one away with the code it was of finds out here what is not tried any more.
func TestEveryThreatRowHasATest(t *testing.T) {
	t.Parallel()
	rows := readThreats(t)
	sources, known, at := map[string]string{}, map[threatRow]bool{}, 0
	for _, row := range rows {
		switch i := slices.Index(threats, row.threat); {
		case i < 0:
			t.Errorf("%q is no row of §15", row.threat)
		case i < at:
			t.Errorf("%q: its checks do not stand together in the order of §15", row.threat)
		default:
			at = i
		}
		if known[row] {
			t.Errorf("%+v stands twice", row)
		}
		known[row] = true
		if _, read := sources[row.file]; !read {
			sources[row.file] = readThreatFile(t, filepath.Join(checkoutRoot, filepath.FromSlash(row.file)))
		}
		if !slices.Contains(testsOf(t, row.file, sources[row.file]), row.test) {
			t.Errorf("%s has no test %q, which tries «%s»", row.file, row.test, row.check)
		}
	}
	for _, threat := range threats {
		if !slices.ContainsFunc(rows, func(row threatRow) bool { return row.threat == threat }) {
			t.Errorf("nothing tries «%s»", threat)
		}
	}
	for _, file := range attackFiles {
		for _, test := range testsOf(t, file, readThreatFile(t, filepath.Join(checkoutRoot, filepath.FromSlash(file)))) {
			if !slices.ContainsFunc(rows, func(row threatRow) bool { return row.file == file && row.test == test }) {
				t.Errorf("%s of %s is not in %s", test, file, threatsFile)
			}
		}
	}
}

var (
	goTest = regexp.MustCompile(`(?m)^func (Test\w+)\(t \*testing\.T\) \{`)
	// rustTest passes over the other attributes and the comments between #[test] and the function.
	rustTest = regexp.MustCompile(`#\[test\]\n(?:\s*(?:#\[|//).*\n)*\s*fn (\w+)\(\)`)
	jsTest   = regexp.MustCompile("(?:test|atDesk)\\([\"`]([^\"`]+)[\"`]")
)

// testsOf are the names of the tests in the source of file, as the runner of its language has them.
func testsOf(t *testing.T, file, source string) []string {
	t.Helper()
	pattern := map[string]*regexp.Regexp{".go": goTest, ".rs": rustTest, ".mjs": jsTest}[filepath.Ext(file)]
	if pattern == nil {
		t.Errorf("%s is of no language whose tests are known here", file)
		return nil
	}
	var names []string
	for _, m := range pattern.FindAllStringSubmatch(source, -1) {
		names = append(names, m[1])
	}
	return names
}

// readThreatFile is the text of a file with the ends of lines of any checkout.
func readThreatFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}
