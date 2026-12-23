package v3store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// Opening is an interaction an installation is given (§4.7): what it came with, an update or an
// event, by its id, once in a call, the account and when it ends.
type Opening struct {
	ID        string
	TgID      int64
	ExpiresAt time.Time
}

// Opened is an interaction given: the account's handle and its itx_.
type Opened struct {
	Account     string
	Interaction string
}

// OpenInteractions gives iid the interactions openings of source in the transaction q, in their order,
// and opens their accounts to it as long. One given before is the same one and ends no sooner. The
// other live interactions of the accounts in writing last until until, as their subscribers wrote
// just now.
func OpenInteractions(ctx context.Context, q *db.Queries, iid string, source v3auth.InteractionSource, openings []Opening,
	writing []int64, until, now time.Time,
) ([]Opened, error) {
	if len(openings) == 0 {
		return nil, nil
	}
	key, err := handleKey(ctx, q, iid)
	if err != nil {
		return nil, err
	}
	accounts := make([]int64, len(openings))
	for i, o := range openings {
		accounts[i] = o.TgID
	}
	handles, err := giveHandles(ctx, q, iid, key, accounts)
	if err != nil {
		return nil, err
	}
	out := make([]Opened, len(openings))
	p := db.OpenAddonInteractionsParams{
		Iid: iid, Source: string(source), TgIds: accounts, Writing: slices.Concat([]int64{}, writing), Until: until.Unix(), Now: now.Unix(),
	}
	for i, o := range openings {
		out[i] = Opened{Account: handles[o.TgID], Interaction: v3auth.InteractionToken(key, source, o.ID, o.TgID)}
		p.Hashes = append(p.Hashes, secure.SHA256Hex(out[i].Interaction))
		p.Accounts = append(p.Accounts, out[i].Account)
		p.Ends = append(p.Ends, o.ExpiresAt.Unix())
	}
	if err := q.OpenAddonInteractions(ctx, p); err != nil {
		return nil, fmt.Errorf("v3store: open the interactions of %q: %w", iid, err)
	}
	return out, nil
}
