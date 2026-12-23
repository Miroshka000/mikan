package v3store

import (
	"context"
	"fmt"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// MenuGrant is an addon with pages in the admin panel, for the panel's menu: what it may do, by
// which a support operator is let to its pages, and the manifest that names them.
type MenuGrant struct {
	IID         string
	Permissions addonauth.Grant
	Manifest    []byte
}

// Menu are the addons whose pages may stand in the menu at now, by iid: a suspended or a stopped one
// is not there, nor one past the developer mode it was approved in.
func Menu(ctx context.Context, q *db.Queries, now time.Time) ([]MenuGrant, error) {
	rows, err := q.ListAddonMenuGrants(ctx, now.Unix())
	if err != nil {
		return nil, fmt.Errorf("v3store: the addons of the menu: %w", err)
	}
	menu := make([]MenuGrant, len(rows))
	for i, row := range rows {
		var g v3auth.GrantRecord
		if err := setPermissions(&g, row.Permissions); err != nil {
			return nil, fmt.Errorf("v3store: the menu: install %q: %w", row.Iid, err)
		}
		menu[i] = MenuGrant{IID: row.Iid, Permissions: g.Permissions, Manifest: row.Body}
	}
	return menu, nil
}
