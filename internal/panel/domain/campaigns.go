package domain

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Ad campaigns: a link to the bot with a campaign's code, and what came of it. An account
// that starts the bot by the link with no subscription yet belongs to the campaign; the
// campaign counts the accounts that came, those that bought a plan (or a priced trial),
// those that renewed, and the money they paid.

// CampaignPrefix starts the /start parameter of a campaign link: /start c_<code>.
const CampaignPrefix = model.CampaignPrefix

var (
	ErrCampaignCode  = errors.New("campaign_code")  // not a code: a-z, 0-9, _ and -, up to 32
	ErrCampaignTaken = errors.New("campaign_taken") // another campaign has the code
)

// objectCampaign is the kind of a campaign an action made (package action).
const objectCampaign = "campaign"

var campaignCode = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// CampaignStats is what came of a campaign over a period.
type CampaignStats struct {
	Came    int64            // accounts that started the bot by the link
	Bought  int64            // of them, accounts that bought a plan or a priced trial
	Renewed int64            // of them, accounts that renewed
	Revenue map[string]int64 // paid, by currency (XTR, RUB in kopecks)
}

type Campaigns struct {
	st  *store.Store
	now func() time.Time
}

func NewCampaigns(st *store.Store, now func() time.Time) *Campaigns {
	return &Campaigns{st: st, now: now}
}

// Create adds a campaign; an empty code gets a random one.
func (c *Campaigns) Create(ctx context.Context, name, code string) (db.Campaign, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		code = strings.ToLower(secure.Token(8))
	}
	if !campaignCode.MatchString(code) {
		return db.Campaign{}, ErrCampaignCode
	}
	var row db.Campaign
	err := c.st.TxRC(ctx, func(q *db.Queries) (err error) {
		row, err = q.CreateCampaign(ctx, db.CreateCampaignParams{Code: code, Name: strings.TrimSpace(name), CreatedAt: c.now().Unix()})
		if err == nil {
			action.Created(ctx, objectCampaign, row.ID)
		}
		return err
	})
	if store.IsUnique(err) {
		return row, ErrCampaignTaken
	}
	return row, err
}

// Tag makes tgID the campaign's when it comes by the link and has no subscription yet; an
// unknown or archived code tags nothing. It reports whether the account was tagged.
func (c *Campaigns) Tag(ctx context.Context, tgID int64, code string) (bool, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	if !campaignCode.MatchString(code) {
		return false, nil
	}
	camp, err := c.st.Q.GetCampaignByCode(ctx, code)
	if errors.Is(err, sql.ErrNoRows) || err == nil && camp.Archived != 0 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var n int64
	err = c.st.TxRC(ctx, func(q *db.Queries) (err error) {
		n, err = q.TagCampaign(ctx, db.TagCampaignParams{TgID: tgID, Now: c.now().Unix(), CampaignID: sql.NullInt64{Int64: camp.ID, Valid: true}})
		return err
	})
	return n > 0, err
}

// Stats is what came of every campaign since since (zero: from the start), by campaign id.
func (c *Campaigns) Stats(ctx context.Context, since time.Time) (map[int64]*CampaignStats, error) {
	from := statsFrom(since)
	came, err := c.st.Q.CampaignArrivals(ctx, from)
	if err != nil {
		return nil, err
	}
	pays, err := c.st.Q.CampaignPayments(ctx, from)
	if err != nil {
		return nil, err
	}
	return campaignStats(came, pays), nil
}

// StatsOf is Stats of the campaigns ids alone.
func (c *Campaigns) StatsOf(ctx context.Context, ids []int64, since time.Time) (map[int64]*CampaignStats, error) {
	from := statsFrom(since)
	arrivals, err := c.st.Q.CampaignArrivalsOf(ctx, db.CampaignArrivalsOfParams{Ids: ids, Since: from})
	if err != nil {
		return nil, err
	}
	paid, err := c.st.Q.CampaignPaymentsOf(ctx, db.CampaignPaymentsOfParams{Ids: ids, Since: from})
	if err != nil {
		return nil, err
	}
	came, pays := make([]db.CampaignArrivalsRow, len(arrivals)), make([]db.CampaignPaymentsRow, len(paid))
	for i, r := range arrivals {
		came[i] = db.CampaignArrivalsRow(r)
	}
	for i, r := range paid {
		pays[i] = db.CampaignPaymentsRow(r)
	}
	return campaignStats(came, pays), nil
}

// statsFrom is since as the queries of the statistics take it.
func statsFrom(since time.Time) sql.NullInt64 {
	if since.IsZero() {
		return sql.NullInt64{Valid: true}
	}
	return sql.NullInt64{Int64: since.Unix(), Valid: true}
}

// campaignStats adds up who came and what they paid, by campaign id.
func campaignStats(came []db.CampaignArrivalsRow, pays []db.CampaignPaymentsRow) map[int64]*CampaignStats {
	out := map[int64]*CampaignStats{}
	of := func(id int64) *CampaignStats {
		s := out[id]
		if s == nil {
			s = &CampaignStats{Revenue: map[string]int64{}}
			out[id] = s
		}
		return s
	}
	for _, r := range came {
		of(r.CampaignID.Int64).Came = r.Came
	}
	type acct struct{ campaign, tg int64 }
	bought, renewed := map[acct]bool{}, map[acct]bool{}
	for _, p := range pays {
		s := of(p.CampaignID.Int64)
		s.Revenue[p.Currency] += p.Amount
		a := acct{p.CampaignID.Int64, p.TgID}
		switch p.Kind {
		case "new", "trial":
			if !bought[a] {
				bought[a] = true
				s.Bought++
			}
		case "renew":
			if !renewed[a] {
				renewed[a] = true
				s.Renewed++
			}
		}
	}
	return out
}
