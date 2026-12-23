package v3store

import (
	"context"
	"fmt"
	"time"

	"mikan/internal/panel/store/db"
)

// linkInvoice is the source of a row that is the address of an invoice; the others are texts.
const linkInvoice = "invoice"

// LinkSources reads what the policy of links takes from the shop (§8.3): the addresses a message
// may have as they are, with no host of theirs opened.
type LinkSources struct {
	q *db.Queries
}

func NewLinkSources(q *db.Queries) *LinkSources { return &LinkSources{q: q} }

// ShopLinks are the addresses of invoices, and the texts of the admin's that may have some in them.
type ShopLinks struct {
	Invoices, Texts []string
}

// Shop reads the addresses of the invoices iid made for recipient since the time given, the newest
// 200; none for a recipient of 0, which is no account. With texts it also reads those of the
// shop's that the bot shows him.
func (s *LinkSources) Shop(ctx context.Context, iid string, recipient int64, since time.Time, texts bool) (ShopLinks, error) {
	rows, err := s.q.ListAddonLinkSources(ctx, db.ListAddonLinkSourcesParams{Iid: iid, Recipient: recipient, Since: since.Unix(), Shop: texts})
	if err != nil {
		return ShopLinks{}, fmt.Errorf("v3store: the links %q may send: %w", iid, err)
	}
	var out ShopLinks
	for _, r := range rows {
		if r.Source == linkInvoice {
			out.Invoices = append(out.Invoices, r.Body)
		} else {
			out.Texts = append(out.Texts, r.Body)
		}
	}
	return out, nil
}
