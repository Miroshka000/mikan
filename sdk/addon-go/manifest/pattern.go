package manifest

import "regexp/syntax"

// patternBudget bounds the patterns of a form together, in instructions of the programs
// Go's regexp compiles them to. A repetition such as x{1000} copies what it repeats, so the 64
// KiB of a manifest could ask for programs of gigabytes, and a stranger's manifest is read
// before the admin approves anything. A pattern of a form rarely takes over a hundred.
const patternBudget = 20000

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

// programSize bounds the instructions of one node: each operator takes one or two of its own,
// and a repetition as many copies of what it repeats as its larger number. syntax.Parse has
// bounded the product of nested repetitions by 1000, so the sum does not overflow.
func programSize(re *syntax.Regexp) int {
	const perOperator = 2
	size := max(len(re.Rune), 1)
	if re.Op == syntax.OpCharClass {
		size = 1 // one instruction, whatever the ranges
	}
	for _, sub := range re.Sub {
		size += programSize(sub) + perOperator
	}
	if re.Op == syntax.OpRepeat {
		size *= max(re.Min, re.Max, 1)
	}
	return size
}
