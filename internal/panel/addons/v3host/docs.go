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
	HostChains(ctx context.Context, of []v3index.Listing) ([]v3index.HostChain, error)
}

// putChains gives every installation of want that is to run and is not the admin's own the documents of
// its chain, and has them lie beside want.json. One whose documents are not all to be had goes with those
// that are: by them the host stops what is revoked, else it runs on what it runs, and says of a new build
// that it could not check it. Neither keeps
// want.json from being written, as others may be waiting to be stopped by it.
func (h *Host) putChains(ctx context.Context, wanted []v3store.Wanted, want Want) {
	if h.chains == nil {
		return
	}
	var iids []string
	var listings []v3index.Listing
	for _, w := range wanted {
		if want.Installs[w.IID].Run && w.SourceKind != v3auth.SourceLocal {
			iids = append(iids, w.IID)
			listings = append(listings, v3index.Listing{Place: v3index.Place{Kind: w.SourceKind, SourceID: w.SourceID}, Ref: w.Ref})
		}
	}
	if len(listings) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, chainsTimeout)
	defer cancel()
	chains, err := h.chains.HostChains(ctx, listings)
	if err != nil {
		h.log.Warn("addons v3: the host is not given the documents of any addon", "err", err)
		return
	}
	for i, iid := range iids {
		in := want.Installs[iid]
		if chains[i].Err != nil {
			h.log.Warn("addons v3: the host is not given every document of an addon", "iid", iid, "err", chains[i].Err)
		}
		if err := h.putChain(chains[i], &in); err != nil {
			h.log.Warn("addons v3: the host is not given the documents of an addon", "iid", iid, "err", err)
			continue
		}
		want.Installs[iid] = in
	}
}

func (h *Host) putChain(chain v3index.HostChain, in *WantInstall) error {
	if len(chain.Documents) == 0 {
		return nil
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
