package v3migrate

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/store/db"
	"mikan/internal/release"
)

const (
	// registryV2Max is the most the index of the registry of v2 may take.
	registryV2Max = 1 << 20
	// identifyTime bounds how long an admin's window waits for it.
	identifyTime = 10 * time.Second
)

// Fetch reads a file of the network by the panel's way out to servers it does not trust
// (addons.Manager.SourceGet). A 404 is no error.
type Fetch func(ctx context.Context, url string, limit int64) (body []byte, status int, err error)

// IdentitiesDeps are what Identities is made of.
type IdentitiesDeps struct {
	Q     *db.Queries
	Fetch Fetch
	// URL is where the registry of v2 publishes its index, and Key signs it.
	URL string
	Key ed25519.PublicKey
	Log *slog.Logger
	Now func() time.Time
}

// Identities learns of which repositories the stopped addons of the registry of v2 were, by their numbers
// on GitHub (§16.7): the panel kept their names alone, and a name goes to whoever takes it. The index of v2
// is read for it, which the registry no longer changes but publishes still.
type Identities struct {
	d     IdentitiesDeps
	index addons.SignedCache[map[string]listedV2]
}

// NewIdentities makes Identities of d.
func NewIdentities(d IdentitiesDeps) *Identities { return &Identities{d: d} }

// listedV2 is what an entry of the index tells of its addon. OwnerID is 0 where it does not say.
type listedV2 struct {
	ID      string `json:"id"`
	RepoID  int64  `json:"repo_id"`
	OwnerID int64  `json:"owner_id"`
	// AddedAt is when the registry took the id, in unix seconds. An update leaves it, and the id stays the
	// repository's while it is listed.
	AddedAt int64 `json:"added_at"`
}

// Fill keeps with the installations what the index tells of those whose repository or owner is not known
// yet. Nobody can do anything about a failure here: the data of such an addon go to nobody, and the window
// says why. It asks no network when there is nothing to learn.
func (x *Identities) Fill(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, identifyTime)
	defer cancel()
	if err := x.fill(ctx); err != nil {
		x.d.Log.Warn("the repositories of the addons of the registry of v2 are not known", "err", err)
	}
}

func (x *Identities) fill(ctx context.Context) error {
	unknown, err := x.d.Q.ListAddonsOfRegistryV2(ctx)
	if err != nil {
		return fmt.Errorf("v3migrate: the addons of the registry of v2: %w", err)
	}
	if len(unknown) == 0 {
		return nil
	}
	listed, err := x.index.Get(ctx, x.d.Now(), x.fetch)
	if err != nil {
		return err
	}
	var found db.IdentifyAddonsV2Params
	for _, a := range unknown {
		e, ok := listed[a.Iid]
		if !ok || e.RepoID <= 0 || e.OwnerID < 0 {
			continue
		}
		if e.AddedAt <= 0 || e.AddedAt > a.ApprovedAt {
			continue // the id was another repository's when the admin approved the addon
		}
		found.Iids, found.RepoIds, found.OwnerIds = append(found.Iids, a.Iid), append(found.RepoIds, e.RepoID), append(found.OwnerIds, e.OwnerID)
	}
	if len(found.Iids) == 0 {
		return nil
	}
	if err := x.d.Q.IdentifyAddonsV2(ctx, found); err != nil {
		return fmt.Errorf("v3migrate: keep the repositories of %d addons: %w", len(found.Iids), err)
	}
	return nil
}

func (x *Identities) fetch(ctx context.Context) (listed map[string]listedV2, err error) {
	get := func(ctx context.Context, url string, limit int64) ([]byte, error) {
		body, status, err := x.d.Fetch(ctx, url, limit)
		if err == nil && status != http.StatusOK {
			err = fmt.Errorf("HTTP %d", status)
		}
		return body, err
	}
	err = release.FetchSigned(ctx, get, x.d.URL, release.SigSuffix, registryV2Max, func(data []byte, sig string) (err error) {
		listed, err = parseRegistryV2(data, sig, x.d.Key)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("v3migrate: the index of the registry of v2: %w", err)
	}
	return listed, nil
}

// parseRegistryV2 reads the entries of the index by id, once it holds by its signature. An id listed twice
// tells of nobody.
func parseRegistryV2(data []byte, sig string, key ed25519.PublicKey) (map[string]listedV2, error) {
	if err := release.VerifyIn(release.CommunityContext, data, sig, key); err != nil {
		return nil, err
	}
	var doc struct {
		Addons []listedV2 `json:"addons"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	listed := make(map[string]listedV2, len(doc.Addons))
	for _, a := range doc.Addons {
		id := a.ID
		if _, twice := listed[id]; twice {
			a = listedV2{}
		}
		listed[id] = a
	}
	return listed, nil
}
