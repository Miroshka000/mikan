package manifest

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strconv"
	"unicode/utf8"
)

// A manifest is a stranger's until the admin approves it, and a pattern of a few characters
// can ask for much: x{1000} copies what it repeats, \pL is a class of hundreds of ranges, and
// each character of a text may visit every instruction of the program. So the patterns of a
// form are bounded together: in what reading them takes, in what they compile to and in what
// matching the texts of the form takes.
const (
	// programBudget bounds the patterns of a form in instructions of the programs Go's regexp
	// compiles them to. One of a form rarely takes over a hundred.
	programBudget = 20_000
	// readBudget bounds reading the patterns of a form in characters of their classes, up to
	// about 40 ns each (readCost).
	readBudget = 1_000_000
	// defaultsMatchBudget and valuesMatchBudget bound the matching in instructions visited, 15 ns
	// each and up to 60 in a wide class: of the defaults, which are the stranger's as well, and of
	// the values the admin enters, long texts and lists among them. A save matches these several
	// times over, so they take a fraction of a second.
	defaultsMatchBudget = 5_000_000
	valuesMatchBudget   = 20_000_000
	// maxGroups bounds the groups of one pattern. Matching keeps the place of each for every
	// instruction of the program, 16 bytes a group: the hundreds that fit into a pattern would take
	// 50 MiB, and with this many a form takes at most 7.
	maxGroups = 20
)

// patternBudget is what the patterns of one form may still take.
type patternBudget struct {
	read, program int
}

func newPatternBudget() patternBudget {
	return patternBudget{read: readBudget, program: programBudget}
}

// take spends the budget on a pattern and returns the instructions it compiles to at most. An
// error, for the author, is a pattern that is not RE2 or is too much with those before it.
func (b *patternBudget) take(text string) (size int, err error) {
	if b.read -= readCost(text); b.read < 0 {
		return 0, fmt.Errorf(`the patterns of the form are too large: together they may have %d classes \p, and fewer beside wide ranges under (?i)`, readBudget/unicodeClassCost)
	}
	size, groups, err := patternCost(text)
	if err != nil {
		return 0, fmt.Errorf("not a pattern of RE2: %w", err)
	}
	if groups > maxGroups {
		return 0, fmt.Errorf("the pattern has %d groups, over %d: write (?:…) for those that only hold their part together", groups, maxGroups)
	}
	if b.program -= size; b.program < 0 {
		return 0, fmt.Errorf("the patterns of the form are too large: together they may compile to %d instructions", programBudget)
	}
	return size, nil
}

// unicodeClassCost is what \p and \P count for in readBudget: reading one takes as long as
// folding so many characters.
const unicodeClassCost = 3000

var (
	unicodeClass = regexp.MustCompile(`\\[pP]`)
	foldsCase    = regexp.MustCompile(`\(\?[a-zA-Z-]*i`)
	// wideRangeEnd is the end of a range beyond ASCII, as \x{…} or as the character itself.
	wideRangeEnd = regexp.MustCompile(`-(?:\\x\{([0-9A-Fa-f]+)\}|([^\x00-\x7F]))`)
)

// readCost bounds the work of syntax.Parse on a pattern without starting it: a class of Unicode
// is copied range by range, and under (?i) a range is gone over character by character. The rest
// goes by the length of the pattern, which the schema bounds.
func readCost(text string) int {
	cost := unicodeClassCost * len(unicodeClass.FindAllStringIndex(text, -1))
	if !foldsCase.MatchString(text) {
		return cost
	}
	for _, end := range wideRangeEnd.FindAllStringSubmatch(text, -1) {
		cost += rangeEnd(end[1], end[2])
	}
	return cost
}

// lastCased is above every character that has another case, U+1E943 the last of them: the rest
// of a range is not gone over.
const lastCased = 0x1ffff

// rangeEnd is the character a range ends with, given in hexadecimal or as it is: as many
// characters as there may be to go over in it.
func rangeEnd(hex, literal string) int {
	if hex == "" {
		r, _ := utf8.DecodeRuneInString(literal)
		return min(int(r), lastCased)
	}
	r, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return lastCased // no character, so the pattern does not compile
	}
	return int(min(r, lastCased))
}

// notOnePass stands before a pattern the package compiles. For a pattern that begins with ^
// regexp may build a second program, which has a copy of the ranges of a class in each
// instruction: tens of megabytes for a class of Unicode repeated. It does so only for a program
// whose first instruction is the ^; this empty group is one before it and matches nothing else.
const notOnePass = "()"

// patternCost bounds the instructions a pattern compiles to from above, without compiling it, and
// counts its groups, (?:…) not among them; an error is a pattern that is not RE2.
func patternCost(text string) (size, groups int, err error) {
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return 0, 0, err
	}
	const (
		matchAndFail = 2
		emptyGroup   = 3 // notOnePass
	)
	return programSize(re) + matchAndFail + emptyGroup, re.MaxCap(), nil
}

// programSize bounds the instructions of one node of a pattern. syntax.Parse has bounded the
// product of nested repetitions by 1000, so the sum does not overflow.
func programSize(re *syntax.Regexp) int {
	size := 0
	for _, sub := range re.Sub {
		size += programSize(sub)
	}
	switch re.Op {
	case syntax.OpLiteral:
		return len(re.Rune)
	case syntax.OpConcat:
		return max(size, 1)
	case syntax.OpAlternate:
		return size + len(re.Sub)
	case syntax.OpCapture, syntax.OpStar, syntax.OpPlus, syntax.OpQuest:
		return size + 2
	case syntax.OpRepeat:
		return max(re.Min, re.Max, 1)*(size+1) + 2
	}
	return 1 // a class, an assertion, nothing
}

// matcher matches the texts of a form with the patterns of its fields. newMatcher makes one: the zero
// matcher has no budget and matches nothing.
type matcher struct {
	patterns patternBudget
	programs map[string]program // by pattern, each compiled once
	visits   int                // the instructions matching may still visit
}

func newMatcher(visits int) matcher {
	return matcher{patterns: newPatternBudget(), programs: map[string]program{}, visits: visits}
}

// program is a compiled pattern; re is nil for one that does not compile within the budget,
// which the form of no manifest Parse took has.
type program struct {
	re   *regexp.Regexp
	size int
}

// check looks for the pattern anywhere in s, as JSON Schema does, and returns the problem of s,
// "" for none. Past the budget it neither compiles nor matches: ProblemTooMuch says nothing of s.
func (m *matcher) check(pattern, s string) string {
	if m.visits <= 0 {
		return ProblemTooMuch
	}
	p, met := m.programs[pattern]
	if !met {
		p = m.compile(pattern)
		m.programs[pattern] = p
	}
	if p.re == nil {
		return ProblemPattern
	}
	if m.visits -= p.size * (utf8.RuneCountInString(s) + 1); m.visits < 0 {
		return ProblemTooMuch
	}
	if !p.re.MatchString(s) {
		return ProblemPattern
	}
	return ""
}

func (m *matcher) compile(pattern string) program {
	size, err := m.patterns.take(pattern)
	if err != nil {
		return program{}
	}
	re, err := regexp.Compile(notOnePass + pattern)
	if err != nil {
		return program{}
	}
	return program{re: re, size: size}
}
