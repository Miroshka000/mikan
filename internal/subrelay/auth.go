package subrelay

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"time"
)

// authCheckEvery is how long the verdict of a revocation check stands. A WAF or a site in
// front of the panel may answer every request without the relay's marks: each of them
// would otherwise cost a check, and hold its request up to two seconds for it.
const authCheckEvery = 30 * time.Second

// credentialsRejected accepts only a nonce-bound revocation signal authenticated by
// a ticket issued after a prior successful login. Unmarked WAF/OwnSite responses,
// redirects and outages are inconclusive and cannot empty everybody's cache. One check
// runs at a time and at most once in authCheckEvery; the requests in between take the
// verdict of the last.
func (p *Proxy) credentialsRejected(parent context.Context) bool {
	now := p.now()
	p.mu.Lock()
	proof := p.relayProof
	if proof == "" || now.Before(p.authCheckedUntil) {
		revoked := proof != "" && p.authRevoked
		p.mu.Unlock()
		return revoked
	}
	p.authCheckedUntil = now.Add(authCheckEvery)
	p.mu.Unlock()
	revoked := p.checkRevoked(parent, proof)
	p.mu.Lock()
	p.authRevoked = revoked
	p.mu.Unlock()
	return revoked
}

// checkRevoked asks the panel whether the relay's key is revoked, showing it proof. The
// verdict is everybody's, so a client that leaves does not cut the check short.
func (p *Proxy) checkRevoked(parent context.Context, proof string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	u := *p.upstream
	u.Path, u.RawPath, u.RawQuery = strings.TrimRight(u.Path, "/")+AuthPath, "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return false
	}
	nonce := rand.Text()
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set(RelayNonceHeader, nonce)
	req.Header.Set(RelayProofHeader, proof)
	req.Header.Set("User-Agent", "mikan-sub")
	p.stats.upstream.Add(1)
	resp, err := p.client.Do(req)
	if err != nil {
		p.stats.failures.Add(1)
		return false
	}
	defer resp.Body.Close()
	stripHopHeaders(resp.Header)
	return resp.StatusCode == http.StatusNoContent && resp.Header.Get(RelayAuthHeader) == "revoked:"+nonce
}
