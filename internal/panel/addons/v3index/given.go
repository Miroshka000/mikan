package v3index

import (
	"errors"
	"fmt"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/secure"
)

// GivenCatalog is the catalog as somebody else has read it: the host, when it moves the addons of before v3
// (v3migrate).
type GivenCatalog struct {
	Root, RootSig, Timestamp, TimestampSig []byte
	// Documents are docs of addons, their publishers' and manifests. Each is verified when it is asked for,
	// as any kept on the disk.
	Documents [][]byte
}

// Take goes on by the catalog g, unless the panel has read a newer one, and does not wait for the network.
// The host refuses what is older than it has seen: a panel whose own first read came from a mirror that lags
// behind would give it documents to refuse. The error is why g does not hold, and changes nothing.
func (x *Index) Take(g GivenCatalog) error {
	p := x.catalog
	x.recall(p)
	c, err := x.verifyGiven(p, g)
	if errors.Is(err, v3trust.ErrRolledBack) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("v3index: the catalog of the host: %w", err)
	}
	for _, b := range append([][]byte{g.Root, g.Timestamp}, g.Documents...) {
		x.keepDocument(secure.SHA256Hex(string(b)), b)
	}
	if have := p.atHand(); have != nil {
		if have.id() == c.id() {
			return nil
		}
		if have.root.SHA256 == c.root.SHA256 {
			c.docs = have.docs
		}
	}
	if !x.keep(p, c) {
		return nil
	}
	p.cache.Reset()
	p.cache.Put(c)
	x.tell(p)
	return nil
}

func (x *Index) verifyGiven(p *place, g GivenCatalog) (c *chain, err error) {
	defer x.guard(p, &err)
	seen, now := p.recorded(), x.now()
	c = &chain{docs: newLibrary()}
	if c.root, err = v3trust.VerifyRoot(p.origin, g.Root, g.RootSig, seen.Root.seen(), now); err != nil {
		return nil, err
	}
	if c.stamp, err = v3trust.VerifyTimestamp(c.root, g.Timestamp, g.TimestampSig, seen.Timestamp.seen(), now); err != nil {
		return nil, err
	}
	stamp := signed(c.stamp.Seen(), string(g.TimestampSig))
	c.kept = record{Root: signed(c.root.Seen(), string(g.RootSig)), Timestamp: &stamp}
	return c, nil
}

// errOvertaken: while a chain was read, a newer one was taken.
var errOvertaken = errors.New("a newer index was taken while this one was read")

// overtakes says whether r is of a newer document than one of next, by the same key. What a key signs
// counts from its own seq (v3trust.Seen).
func (r record) overtakes(next record) bool {
	return r.Root.newer(next.Root) || r.Timestamp.orNone().newer(*next.Timestamp.orNone())
}

func (d signedDocument) newer(than signedDocument) bool { return d.Key == than.Key && d.Seq > than.Seq }
