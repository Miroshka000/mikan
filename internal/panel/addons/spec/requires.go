package spec

import "slices"

// MissingScope is a scope the one named does nothing without and a grant does not hold, by what held
// says of it; "" for none (§4.3). bot:notices tells the holder of the bot alone, and until phase 2
// bot:chats posts through his proxy alone: a grant has either beside bot:holder and loses it along
// with that one.
func MissingScope(scope string, held func(scope string) bool) string {
	s := Scopes[scope]
	needs := s.Requires
	if OpenPhase == 1 {
		needs = slices.Concat(needs, s.RequiresInPhase1)
	}
	for _, needed := range needs {
		if !held(needed) {
			return needed
		}
	}
	return ""
}
