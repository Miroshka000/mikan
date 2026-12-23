package v3store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

const (
	// secretKeep is how long a secret that no manifest of its installation declares stays after
	// the installation changed last or the secret was entered. An update that no longer declares
	// it may turn out bad, and the version before it, approved again, needs it: many services
	// show a key once. One entered for an update that never ran waits for the update as long.
	secretKeep = 7 * 24 * time.Hour
	// secretPage is how many installations a page of the sweep of secrets has, with the manifests
	// of each, 64 KiB at most.
	secretPage = 50
)

// SealedSecret is a secret of an installation as the database keeps it (§9.3): its value
// encrypted by the key KeyID names (v3secrets.Keyring). The value itself never comes here.
type SealedSecret struct {
	Name       string
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
	// Terms are what the admin entered the value for or agreed to since (spec.SecretTerms).
	Terms string
	// SetAt is when the value was entered last. Put takes the time of its own clock.
	SetAt time.Time
}

// Secrets keeps the secrets of the installations in addon_secrets.
type Secrets struct {
	q   *db.Queries
	now func() time.Time
}

// NewSecrets reads through q; the changes go through the caller's transaction.
func NewSecrets(q *db.Queries, now func() time.Time) *Secrets {
	return &Secrets{q: q, now: now}
}

// Sealed are the secrets of iid among names, in no order. One without a value is not there.
func (s *Secrets) Sealed(ctx context.Context, iid string, names []string) ([]SealedSecret, error) {
	rows, err := s.q.ListAddonSecrets(ctx, db.ListAddonSecretsParams{Iid: iid, Names: orEmpty(names)})
	if err != nil {
		return nil, fmt.Errorf("v3store: secrets of %q: %w", iid, err)
	}
	sealed := make([]SealedSecret, len(rows))
	for i, r := range rows {
		sealed[i] = SealedSecret{Name: r.Name, KeyID: r.KeyID, Nonce: r.Nonce, Ciphertext: r.Ciphertext, Terms: r.Terms, SetAt: time.Unix(r.SetAt, 0)}
	}
	return sealed, nil
}

// SealedOf are the secrets of each of iids, by iid and in no order, in one query. An installation
// without any is not there.
func (s *Secrets) SealedOf(ctx context.Context, iids []string) (map[string][]SealedSecret, error) {
	rows, err := s.q.ListAddonSecretsOfInstalls(ctx, orEmpty(iids))
	if err != nil {
		return nil, fmt.Errorf("v3store: secrets of %d installations: %w", len(iids), err)
	}
	sealed := map[string][]SealedSecret{}
	for _, r := range rows {
		sealed[r.Iid] = append(sealed[r.Iid], SealedSecret{Name: r.Name, KeyID: r.KeyID, Nonce: r.Nonce, Ciphertext: r.Ciphertext, Terms: r.Terms, SetAt: time.Unix(r.SetAt, 0)})
	}
	return sealed, nil
}

// Put writes secrets, each over the value iid had, in the caller's transaction q with their line
// of the journal, which has the names alone (§6.9). by is the admin who entered them, 0 the
// panel. v3auth.ErrNotFound: iid is no installation of protocol 3, or it is removed, and what its
// removal deleted does not come back (§9.4).
func (s *Secrets) Put(ctx context.Context, q *db.Queries, iid string, secrets []SealedSecret, by int64) error {
	if len(secrets) == 0 {
		return nil
	}
	now := s.now()
	put := db.PutAddonSecretsParams{Iid: iid, SetAt: now.Unix(), SetBy: nullID(by)}
	for _, x := range secrets {
		put.Names, put.KeyIds = append(put.Names, x.Name), append(put.KeyIds, x.KeyID)
		put.Nonces, put.Ciphertexts = append(put.Nonces, x.Nonce), append(put.Ciphertexts, x.Ciphertext)
		put.Terms = append(put.Terms, x.Terms)
	}
	written, err := q.PutAddonSecrets(ctx, put)
	if err != nil {
		return fmt.Errorf("v3store: write secrets of %q: %w", iid, err)
	}
	if written == 0 {
		return v3auth.ErrNotFound
	}
	return writeAudit(ctx, q, now, by, "addon.secret_set", iid, map[string]any{"secrets": put.Names})
}

// Clear deletes the secrets of iid among names in the caller's transaction q, with a line of the
// journal for those that had a value.
func (s *Secrets) Clear(ctx context.Context, q *db.Queries, iid string, names []string, by int64) error {
	cleared, err := q.DeleteAddonSecrets(ctx, db.DeleteAddonSecretsParams{Iid: iid, Names: orEmpty(names)})
	if err != nil {
		return fmt.Errorf("v3store: clear secrets of %q: %w", iid, err)
	}
	if len(cleared) == 0 {
		return nil
	}
	slices.Sort(cleared)
	return writeAudit(ctx, q, s.now(), by, "addon.secret_cleared", iid, map[string]any{"secrets": cleared})
}

// carrySecretTerms gives the secrets of iid that the builds of both manifests declare the terms of next,
// which takes the place of was, nil for none: the window of consent told what it changes in them. One whose value was
// not for the build before (spec.SecretKeeps), or that this build had not, keeps its terms: there it
// told of a new secret.
func carrySecretTerms(ctx context.Context, q *db.Queries, iid string, was *v3auth.GrantRecord, next string) error {
	if was == nil || was.ManifestSHA256 == next {
		return nil
	}
	kept, err := q.ListAddonSecretTerms(ctx, iid)
	if err != nil {
		return fmt.Errorf("v3store: the terms of the secrets of %q: %w", iid, err)
	}
	if len(kept) == 0 {
		return nil
	}
	before, err := heldSecrets(ctx, q, was.ManifestSHA256)
	if err != nil {
		return err
	}
	now, err := heldSecrets(ctx, q, next)
	if err != nil {
		return err
	}
	carried := db.SetAddonSecretTermsParams{Iid: iid}
	for _, row := range kept {
		old, had := before[row.Name]
		asked, has := now[row.Name]
		if !had || !has {
			continue
		}
		terms, err := carriedTerms(row.Terms, old, asked)
		if err != nil {
			return fmt.Errorf("v3store: the terms of the secret %q of %q: %w", row.Name, iid, err)
		}
		carried.Names, carried.Terms = append(carried.Names, row.Name), append(carried.Terms, terms)
	}
	if err := q.SetAddonSecretTerms(ctx, carried); err != nil {
		return fmt.Errorf("v3store: the terms of the secrets of %q: %w", iid, err)
	}
	return nil
}

// carriedTerms are the terms of a value kept with terms once asked takes the place of old.
func carriedTerms(terms string, old, asked manifest.Secret) (string, error) {
	if inUse, err := spec.SecretKeeps(terms, old); err != nil || !inUse {
		return terms, err
	}
	return spec.SecretTerms(asked)
}

// heldSecrets are the secrets of the manifest sha256, none for one this panel no longer takes: the
// window of consent shows all of an update as new then.
func heldSecrets(ctx context.Context, q *db.Queries, sha256 string) (map[string]manifest.Secret, error) {
	body, err := q.GetAddonGrantManifest(ctx, sha256)
	if err != nil {
		return nil, fmt.Errorf("v3store: manifest %s: %w", sha256, err)
	}
	m, err := manifest.Parse(body)
	if err != nil {
		return nil, nil //nolint:nilerr // see above
	}
	return spec.UsableSecrets(m), nil
}

// OfOtherKeys counts by iid the secrets another key than keyID encrypted: all of them for "", a
// panel without a key.
func (s *Secrets) OfOtherKeys(ctx context.Context, keyID string) (map[string]int64, error) {
	rows, err := s.q.CountAddonSecretsOfOtherKeys(ctx, keyID)
	if err != nil {
		return nil, fmt.Errorf("v3store: secrets of other keys: %w", err)
	}
	counts := make(map[string]int64, len(rows))
	for _, r := range rows {
		counts[r.Iid] = r.Secrets
	}
	return counts, nil
}

// sweepSecrets deletes the secrets no manifest of their installation declares, secretKeep after
// the installation changed last, its build among the changes, and the secret was entered: those of
// the version an update left, and of an update that did not come to run. The manifests are of both slots of the grant, and the installation's own, for one without
// a grant yet. They are read here and not in SQL, where a text PostgreSQL does not take (JSON's
// \u0000, which a manifest may have) would fail the sweep of every other installation.
func sweepSecrets(ctx context.Context, q *db.Queries, now time.Time) error {
	before := now.Add(-secretKeep).Unix()
	var errs []error
	for after := ""; ; {
		rows, err := q.ListAddonSecretManifests(ctx, db.ListAddonSecretManifestsParams{After: after, Before: before, Lim: secretPage})
		if err != nil {
			return errors.Join(append(errs, fmt.Errorf("v3store: sweep the secrets: their manifests: %w", err))...)
		}
		gone, installs, err := undeclaredSecrets(rows)
		errs = append(errs, err)
		if len(gone.Names) > 0 {
			gone.Before = before
			if _, err := q.DeleteUndeclaredAddonSecrets(ctx, gone); err != nil {
				return errors.Join(append(errs, fmt.Errorf("v3store: sweep the secrets: %w", err))...)
			}
		}
		if installs < secretPage {
			return errors.Join(errs...)
		}
		after = rows[len(rows)-1].Iid
	}
}

// undeclaredSecrets are the secrets of a page of the sweep that no manifest of their installation
// declares, and the number of the page's installations. One with a manifest that does not read
// keeps its secrets, and the error names it.
func undeclaredSecrets(rows []db.ListAddonSecretManifestsRow) (gone db.DeleteUndeclaredAddonSecretsParams, installs int, err error) {
	var errs []error
	for i := 0; i < len(rows); installs++ {
		iid, undeclared := rows[i].Iid, rows[i].Names
		for ; i < len(rows) && rows[i].Iid == iid; i++ {
			gone.Seen = append(gone.Seen, rows[i].Sha256)
			declared, err := declaredSecrets(rows[i].Body)
			if err != nil {
				errs = append(errs, fmt.Errorf("v3store: sweep the secrets: manifest %s of %q: %w", rows[i].Sha256, iid, err))
				undeclared = nil
				continue
			}
			undeclared = slices.DeleteFunc(undeclared, func(name string) bool { _, ok := declared[name]; return ok })
		}
		for _, name := range undeclared {
			gone.Iids, gone.Names = append(gone.Iids, iid), append(gone.Names, name)
		}
	}
	return gone, installs, errors.Join(errs...)
}

// declaredSecrets are the secrets of a manifest by name (spec.UsableSecrets), none for no manifest. The panel took the
// body by manifest.Parse, so its keys are the contract's own, each once, and encoding/json reads
// them as Parse did.
func declaredSecrets(body []byte) (map[string]manifest.Secret, error) {
	if body == nil {
		return nil, nil
	}
	var secrets struct {
		Secrets map[string]manifest.Secret `json:"secrets"`
	}
	if err := json.Unmarshal(body, &secrets); err != nil {
		return nil, err
	}
	return spec.UsableSecrets(&manifest.Manifest{Secrets: secrets.Secrets}), nil
}
