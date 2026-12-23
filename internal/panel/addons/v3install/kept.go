package v3install

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// KeptData is what the admin decides on the data a removed installation of the addon left for its 30
// days (§9.4): the KV and the handles of the accounts. A signed addon proves by its key that they are
// its own and gets them back without a word. An unsigned local/<name> proves nothing by its name, which
// any manifest may carry, so there the admin says which it is.
type KeptData struct {
	// Transfer is the iid of the removed installation whose data the addon gets, "" for no word.
	Transfer string
	// Discard deletes them before the new code runs.
	Discard bool
}

// outcome is what became of the data, for the journal.
func (k KeptData) outcome() string {
	if k.Discard {
		return "discarded"
	}
	return "transferred"
}

// KeptDataError: the order does not say what becomes of the data kept, or speaks of data there are not.
type KeptDataError struct {
	// IID is the removed installation whose data wait for the decision, "" when there is none.
	IID string
	// Asked is what the order said.
	Asked KeptData
}

func (e *KeptDataError) Error() string {
	if e.IID == "" {
		return "v3install: no removed installation of the addon has kept its data"
	}
	return "v3install: what becomes of the data of the removed " + e.IID + " is not decided"
}

// check holds the decision to removed, the installation whose data are kept, "" for none.
func (k KeptData) check(removed string, signed bool) error {
	decided := k.Discard != (k.Transfer != "") && (k.Discard || k.Transfer == removed)
	switch {
	case k == (KeptData{}) && (removed == "" || signed):
		return nil
	case removed != "" && decided:
		return nil
	}
	return &KeptDataError{IID: removed, Asked: k}
}

// checkKept refuses an order that leaves the data of a removed installation undecided. target is the
// installation the order updates, which goes on with its own.
func (s *Service) checkKept(ctx context.Context, q *db.Queries, o Order, target *v3store.InstallCard) error {
	signed := o.Version.PublisherFP != ""
	if signed && o.Kept == (KeptData{}) {
		return nil
	}
	removed := ""
	if target == nil {
		var err error
		removed, err = q.RemovedAddonOfPair(ctx, db.RemovedAddonOfPairParams{Ref: o.Version.Ref, PublisherFp: o.Version.PublisherFP,
			Official: v3auth.OfficialRef(o.Version.Ref, o.Version.Kind), Since: s.d.Now().Add(-v3store.RemovedKeep).Unix()})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("v3install: the data kept of %s: %w", o.Version.Ref, err)
		}
	}
	return o.Kept.check(removed, signed)
}
