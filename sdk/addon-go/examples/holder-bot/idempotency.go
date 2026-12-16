package main

import "fmt"

// idemSeq builds Idempotency-Key values the way the SDK does (the addons-v3/runtime docs):
// <kind>:<stable id>:<n>. The id does not change when the panel redelivers the
// same update, event or job, and n counts mutations inside one handler, so a
// redelivered update repeats exactly the same keys and the panel replays its
// stored replies instead of issuing a second invoice.
type idemSeq struct {
	kind string
	id   string
	n    int
}

func newIdemSeq(kind, id string) *idemSeq { return &idemSeq{kind: kind, id: id} }

func (s *idemSeq) next() string {
	s.n++
	return fmt.Sprintf("%s:%s:%d", s.kind, s.id, s.n)
}
