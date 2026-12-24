package v3install

import (
	"slices"

	"mikan/internal/panel/addons/v3consent"
)

// KeptData is what the admin decides on the data of an installation of before (previous.go): the KV and the
// handles of the accounts. The addon's own removed installation gives them back for 30 days without a word
// when it is signed, as its key proves that they are its own (§9.4). An unsigned local/<name> proves nothing
// by its name, which any manifest may carry, so there the admin says which it is, and so he does of an addon
// of v1 or v2 whose place the version takes (§16.7).
type KeptData struct {
	// Transfer is the iid of the installation whose data the addon gets, "" for no word.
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
	// IID is the installation whose data wait for the decision, "" when there is none.
	IID string
	// Asked is what the order said.
	Asked KeptData
}

func (e *KeptDataError) Error() string {
	if e.IID == "" {
		return "v3install: there are no data to give the addon by that word"
	}
	return "v3install: what becomes of the data of " + e.IID + " is not decided"
}

// pick is the one of previous whose place the version takes by the decision k, nil for none: it installs
// under an iid of its own then.
func (k KeptData) pick(previous []predecessor) (*predecessor, error) {
	refused := &KeptDataError{Asked: k}
	own := slices.IndexFunc(previous, func(p predecessor) bool { return p.own })
	if own >= 0 && previous[own].Decide {
		refused.IID = previous[own].IID
	}
	switch {
	case k == (KeptData{}):
		if refused.IID != "" {
			return nil, refused
		}
	case k.Discard && k.Transfer != "":
		return nil, refused
	case k.Transfer != "":
		own = slices.IndexFunc(previous, func(p predecessor) bool { return p.IID == k.Transfer && p.Proof != v3consent.ProofNone })
		if own < 0 {
			return nil, refused
		}
	case own < 0:
		return nil, refused
	}
	if own < 0 {
		return nil, nil
	}
	return &previous[own], nil
}
