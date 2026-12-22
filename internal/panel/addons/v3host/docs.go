package v3host

import (
	"context"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3index"
)

// chainsTimeout bounds what the documents of all chains may take of a write of want.json: a stop is in
// that file as well.
const chainsTimeout = 2 * time.Second

// Chains are the documents the host checks a build by before it starts it (v3index.Index).
type Chains interface {
	HostChain(ctx context.Context, at v3index.Place, ref string) (v3index.HostChain, error)
}

// putChains gives every installation of want that is to run and is not the admin's own the documents of
// its chain, and has them lie beside want.json. One whose documents are not to be had goes without them:
// the host runs on what it runs, and says of a new build that it could not check it. Neither keeps
// want.json from being written, as others may be waiting to be stopped by it.
func (h *Host) putChains(ctx context.Context, wanted []v3store.Wanted, want Want) {
	if h.chains == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, chainsTimeout)
	defer cancel()
	for _, w := range wanted {
		in, named := want.Installs[w.IID]
		if !named || !in.Run || w.SourceKind == v3auth.SourceLocal {
			continue
		}
		if err := h.putChain(ctx, w, &in); err != nil {
			h.log.Warn("addons v3: the host is not given the documents of an addon", "iid", w.IID, "err", err)
			continue
		}
		want.Installs[w.IID] = in
	}
}

func (h *Host) putChain(ctx context.Context, w v3store.Wanted, in *WantInstall) error {
	chain, err := h.chains.HostChain(ctx, v3index.Place{Kind: w.SourceKind, SourceID: w.SourceID}, w.Ref)
	if err != nil {
		return err
	}
	docs := make([]WantDoc, len(chain.Documents))
	for i, d := range chain.Documents {
		if !h.has(DocDir, d.SHA256, DocMaxBytes) {
			if err := writeFile(h.at(DocDir, d.SHA256), d.Body); err != nil {
				return fmt.Errorf("v3host: %s %s: %w", d.Name, d.SHA256, err)
			}
		}
		docs[i] = WantDoc{Doc: d.Name, SHA256: d.SHA256, Sig: d.Sig}
	}
	in.Docs = docs
	if chain.URL != "" {
		in.Source = &WantSource{URL: chain.URL, Key: chain.Key}
	}
	return nil
}
