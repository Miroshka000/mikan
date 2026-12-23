package proxy

import (
	"context"

	"mikan/internal/panel/addons/bot/values"
)

// place is one of maxWorks, held by work that gives it back while it waits for the network.
type place struct {
	take    func() (release func(), err error)
	release func() // nil while it is not held
}

func (p *place) enter() (err error) {
	p.release, err = p.take()
	return err
}

func (p *place) leave() {
	if p.release != nil {
		p.release()
		p.release = nil
	}
}

// away does wait without the place, and takes one again after it.
func (p *place) away(wait func() error) error {
	p.leave()
	if err := wait(); err != nil {
		return err
	}
	return p.enter()
}

// apartFrom is of, which asks the network for its links away from the place.
func (p *place) apartFrom(of *values.Resolver) *values.Resolver {
	apart := *of
	apart.Links = linksApart{Links: of.Links, at: p}
	return &apart
}

// linksApart are Links whose HappLinks, which may wait for Happ's service, goes without the place.
type linksApart struct {
	values.Links
	at *place
}

func (l linksApart) HappLinks(ctx context.Context, tokens []string) (links map[string]string, err error) {
	err = l.at.away(func() (err error) {
		links, err = l.Links.HappLinks(ctx, tokens)
		return err
	})
	return links, err
}
