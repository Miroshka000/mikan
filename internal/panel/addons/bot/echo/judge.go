package echo

import (
	"strings"

	"mikan/internal/panel/panelimport"
)

// judge says what of a string is a secret. The finder asks it about the same words whatever it
// answers, so one that only collects them (candidates) is asked about all that another one is
// asked about later (confirmed).
type judge interface {
	// token: word, of minToken to maxToken letters, digits, "_" and "-", is a subscription's
	// token.
	token(word string) bool
	// segment: a part of an address's path, behind before, is the token of an imported link.
	segment(before, part string) bool
	// signed: an old panel signed token, which has the form of its tokens.
	signed(token string) bool
	// linkCode: the panel signed word, as long as a code is, to link a subscription.
	linkCode(word string) bool
}

// maxCandidates bounds the words of one document the database is asked about: several times
// what a message with a quoted one can hold unless somebody fills it for that. A word past it is
// cut out unasked.
const maxCandidates = 1000

// candidates collects what to ask the database about.
type candidates struct {
	words map[string]struct{}
	files map[string]struct{} // unique ids of files
	taken int                 // of the document at hand
}

func (c *candidates) token(word string) bool {
	c.take(word)
	return false
}

func (c *candidates) segment(_, part string) bool {
	c.take(part)
	return false
}

func (c *candidates) take(word string) {
	if _, ok := c.words[word]; ok || c.taken >= maxCandidates {
		return
	}
	c.words[word] = struct{}{}
	c.taken++
}

func (*candidates) signed(string) bool   { return false }
func (*candidates) linkCode(string) bool { return false }

// confirmed knows what the database said of the candidates.
type confirmed struct {
	code    func(word string) bool
	asked   map[string]struct{}
	tokens  map[string]bool
	media   map[string]bool // unique ids of the pictures the panel sent
	oldPath string          // the path the imported links lie under, "" when they are off
	old     panelimport.Verifier
}

func (c *confirmed) token(word string) bool {
	_, asked := c.asked[word]
	return !asked || c.tokens[word]
}

// segment: an imported token may be short, 3x-ui's admin makes up his own. It is one only where
// the panel serves it (panelimport.LinkToken).
func (c *confirmed) segment(before, part string) bool {
	return c.oldPath != "" && strings.HasSuffix(before, "/"+c.oldPath+"/") && c.token(part)
}

func (c *confirmed) signed(token string) bool {
	_, _, ok := c.old.Who(token)
	return ok
}

func (c *confirmed) linkCode(word string) bool { return c.code(word) }

// shapes takes what looks like a secret for one, for a text nobody asks the database about.
type shapes struct{ code func(word string) bool }

func (shapes) token(word string) bool {
	return len(word) == nativeToken && strings.IndexFunc(word, notAlnum) < 0
}

func (shapes) segment(before, part string) bool {
	return len(part) >= minToken && strings.Contains(before, "://")
}

func (shapes) signed(string) bool { return false }

func (s shapes) linkCode(word string) bool { return s.code(word) }
