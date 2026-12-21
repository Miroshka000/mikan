package manifest

import (
	"regexp"
	"regexp/syntax"
)

// A manifest is a stranger's until the admin approves it, and a pattern of a few characters
// can ask for much: x{1000} copies what it repeats, and each character of a text may visit
// every instruction of the program. So the patterns of a form are bounded together, in what
// they compile to and in what matching the texts of the form takes.
const (
	// patternBudget bounds the patterns of a form in instructions of the programs Go's regexp
	// compiles them to. One of a form rarely takes over a hundred.
	patternBudget = 20000
	// matchBudget bounds the matching in instructions visited, up to about 15 ns each.
	matchBudget = 5_000_000
)

// patternCost bounds the instructions a pattern compiles to from above, without compiling it;
// an error is a pattern that is not RE2.
func patternCost(text string) (int, error) {
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return 0, err
	}
	const matchAndFail = 2
	return programSize(re) + matchAndFail, nil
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

// matcher matches the texts of a form with the patterns of its fields.
type matcher struct {
	programs map[string]program // by pattern, each compiled once
	visited  int                // instructions, against matchBudget
}

// program is a compiled pattern; re is nil for one that does not compile within the budget,
// which the form of no manifest Parse took has.
type program struct {
	re   *regexp.Regexp
	size int
}

// matches looks for the pattern anywhere in s, as JSON Schema does. Past the budget nothing
// matches: a value the form cannot be held to is not taken.
func (m *matcher) matches(pattern, s string) bool {
	p, met := m.programs[pattern]
	if !met {
		p = compile(pattern)
		if m.programs == nil {
			m.programs = map[string]program{}
		}
		m.programs[pattern] = p
	}
	if m.visited <= matchBudget {
		m.visited += p.size * (len(s) + 1)
	}
	return p.re != nil && m.visited <= matchBudget && p.re.MatchString(s)
}

func compile(pattern string) program {
	size, err := patternCost(pattern)
	if err != nil || size > patternBudget {
		return program{}
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return program{}
	}
	return program{re: re, size: size}
}
