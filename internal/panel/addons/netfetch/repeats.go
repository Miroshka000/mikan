package netfetch

import "strings"

const (
	// repeatStretch are the bytes a text has in common with itself further on for that to be a repeat:
	// a head of a needle in hex holds as many.
	repeatStretch = (headPlaces + 1) / 2
	// repeatsMax is how often a text may start again in itself. A key of random characters never does.
	repeatsMax = 4
)

// repeats says whether a text starts again in itself, in any case of its letters, more than
// repeatsMax times: thirty-seven letters a in a row do. A search of an answer
// that has a long run of them would follow each start at once, and how long it takes would be up to the
// text. This is told by the value alone, before it goes out. The search is for the text without the
// blanks around it as well (newRedactor), and with them that one does not start again.
func repeats(text string) bool {
	bare := strings.TrimSpace(text)
	return startsAgain(text) || len(bare) < len(text) && startsAgain(bare)
}

func startsAgain(text string) bool {
	starts := 0
	// common[i] is how long the text goes on from i as it does from its start; the furthest such
	// stretch found is from..to.
	common, from, to := make([]int32, len(text)), 0, 0
	for i := 1; i < len(text); i++ {
		n := 0
		if i < to {
			n = min(to-i, int(common[i-from]))
		}
		for i+n < len(text) && anyCase[text[n]] == anyCase[text[i+n]] {
			n++
		}
		common[i] = int32(n) // at most the length of what goes out, some tens of KiB
		if i+n > to {
			from, to = i, i+n
		}
		if n >= repeatStretch {
			if starts++; starts > repeatsMax {
				return true
			}
		}
	}
	return false
}
