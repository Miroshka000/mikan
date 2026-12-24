// Package domain holds the business rules for users, tariffs and the slot pool.
package domain

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The states of a user (State).
const (
	StateActive   = model.StateActive
	StateExpiring = model.StateExpiring
	StateLimited  = model.StateLimited
	StateExpired  = model.StateExpired
	StateDisabled = model.StateDisabled
)

const day = int64(24 * time.Hour / time.Second)

var (
	ErrNotFound = model.ErrNotFound
	ErrNoSlots  = errors.New("no free slots")
)

// State derives what the user can do right now; limited and expired are never stored.
// grants is what is left of the user's active main grants (GrantsLeft.Main): a user past
// the base quota with grants left is not limited. The rule is the model's: the bot addon
// computes the same.
func State(u db.User, grants int64, now time.Time) string {
	return model.State(model.User(u), grants, now)
}

func CanConnect(state string) bool { return state == StateActive || state == StateExpiring }

// ExpiringWithin is model.ExpiringWindow in seconds: the expiring_within of the queries that
// work State out in the database.
const ExpiringWithin = int64(model.ExpiringWindow / time.Second)

// CountStates counts the users in each State in the database, without loading them.
func CountStates(ctx context.Context, q *db.Queries, now time.Time) (db.CountUserStatesRow, error) {
	return q.CountUserStates(ctx, db.CountUserStatesParams{Now: now.Unix(), ExpiringWithin: ExpiringWithin})
}

// NextReset is when the traffic counter of the current period drops to zero (model.NextReset).
func NextReset(u db.User, now time.Time) (time.Time, bool) {
	return model.NextReset(model.User(u), now)
}

// Changes tells the node syncer what to push after a mutation.
type Changes interface {
	PoliciesChanged()
	SlotsChanged()
}

type Users struct {
	st      *store.Store
	set     *settings.Settings
	now     func() time.Time
	pool    *Pool
	changes Changes
	hub     *events.Hub // woken after a user is made; nil: no one waits
}

// SetEvents connects the hub that wakes the addons reading the feed (events.UserCreated is
// written in the transaction that makes the user).
func (s *Users) SetEvents(h *events.Hub) { s.hub = h }

func NewUsers(st *store.Store, pool *Pool, changes Changes, now func() time.Time) *Users {
	return &Users{st: st, set: settings.New(st.Q), now: now, pool: pool, changes: changes}
}

// Where a user came from, kept for the admin's list (users.source). It is a record, not a
// permission: nothing reads it to decide what a user may do.
const (
	UserFromAdmin  = "admin"  // made in the panel or by an API key
	UserFromWeb    = "web"    // bought on the subscription site
	UserFromBot    = "bot"    // bought in the Telegram bot
	UserFromTrial  = "trial"  // the bot's free trial
	UserFromImport = "import" // brought over from another panel
	UserFromFree   = "free"   // the free plan, taken in the bot or the Mini App
	UserFromAddon  = "addon"  // made by an addon
)

// UserOrigins lists them in the order the list shows them.
var UserOrigins = []string{UserFromAdmin, UserFromBot, UserFromWeb, UserFromTrial, UserFromFree, UserFromAddon, UserFromImport}

// ValidOrigin tells a source the database accepts.
func ValidOrigin(s string) bool { return slices.Contains(UserOrigins, s) }

type CreateInput struct {
	Name     string
	Contact  string
	Note     string
	Tags     []string
	TariffID int64
	// TermDays is the term bought (a payment's); invalid: the tariff's own.
	TermDays sql.NullInt64
	// ExpiresAt sets an exact end timestamp (instead of TermDays / tariff duration).
	ExpiresAt *time.Time
	// Source is where the user comes from; empty: UserFromAdmin. Every path that makes
	// users names its own.
	Source string
	// TgID is the Telegram account that buys or takes the user, 0 for the admin's: it goes
	// to the addons with events.UserCreated, nothing else reads it.
	TgID int64
	// StartsOnConnect makes the term wait for the first connection (starts.go); nil: as the
	// tariff says (TariffLifecycle.StartOnConnect). A term without an end waits for nothing,
	// and an import's users bring theirs running.
	StartsOnConnect *bool
}

// Create makes a user the admin names (the panel, an API key): the name is checked as
// CleanUserName does.
func (s *Users) Create(ctx context.Context, in CreateInput) (db.User, error) {
	name, err := CleanUserName(in.Name)
	if err != nil {
		return db.User{}, err
	}
	in.Name = name
	var u db.User
	err = s.makeUsers(ctx, func(q *db.Queries) (err error) {
		u, err = s.createTx(ctx, q, in, false)
		return err
	})
	return u, err
}

// makeUsers runs fn, which makes users on q, in one transaction: once more after the pool is
// topped up when it ran out of slots (WithSlots). The nodes are told once, after the commit.
func (s *Users) makeUsers(ctx context.Context, fn func(q *db.Queries) error) error {
	if err := s.WithSlots(ctx, func() error { return s.st.Tx(ctx, fn) }); err != nil {
		return err
	}
	s.hub.Kick()
	s.changes.PoliciesChanged()
	return nil
}

// liveTariff is the tariff of id a new user is made of; anyTariff also takes an archived one
// (one that was paid for before the admin archived it).
func liveTariff(ctx context.Context, q *db.Queries, id int64, anyTariff bool) (db.Tariff, error) {
	t, err := q.GetTariff(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && t.Archived != 0 && !anyTariff) {
		return db.Tariff{}, fmt.Errorf("tariff %d: %w", id, ErrNotFound)
	}
	return t, err
}

// createTx makes a user on q's transaction; anyTariff also takes an archived tariff.
func (s *Users) createTx(ctx context.Context, q *db.Queries, in CreateInput, anyTariff bool) (db.User, error) {
	t, err := liveTariff(ctx, q, in.TariffID, anyTariff)
	if err != nil {
		return db.User{}, err
	}
	return s.createOfTariff(ctx, q, in, t)
}

// createOfTariff makes a user of the tariff t, read by the caller, on q's transaction, and
// tells the addons of it.
func (s *Users) createOfTariff(ctx context.Context, q *db.Queries, in CreateInput, t db.Tariff) (db.User, error) {
	u, err := s.makeOfTariff(ctx, q, in, t)
	if err != nil {
		return u, err
	}
	return u, s.toldCreated(ctx, q, u, in.TgID)
}

// toldCreated tells the addons of the user u, made for the account tgID (0: none), in the
// transaction that made it: never of a user that rolled back. An import is a bulk move of
// people who already have their subscriptions: no one to welcome, and thousands of events.
func (s *Users) toldCreated(ctx context.Context, q *db.Queries, u db.User, tgID int64) error {
	if u.Source == UserFromImport {
		return nil
	}
	return feed.Emit(ctx, q, s.now(), events.UserCreated, u.ID, tgID, events.User{Source: u.Source, TariffID: u.TariffID.Int64},
		events.UserCreated+":"+strconv.FormatInt(u.ID, 10))
}

// makeOfTariff is createOfTariff before the addons are told: a batch puts its users into their
// folder and group first.
func (s *Users) makeOfTariff(ctx context.Context, q *db.Queries, in CreateInput, t db.Tariff) (db.User, error) {
	now := s.now().Unix()
	tags, err := EncodeTags(in.Tags)
	if err != nil {
		return db.User{}, err
	}
	source := cmp.Or(in.Source, UserFromAdmin)
	if !ValidOrigin(source) {
		return db.User{}, fieldErr("source", "bad_source")
	}
	slot, err := q.TakeFreeSlot(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return db.User{}, ErrNoSlots
	}
	if err != nil {
		return db.User{}, err
	}
	expiresAt := tariffExpiry(time.Unix(now, 0), durationTariff{termDays(t, in.TermDays), t.BillingDay})
	if in.ExpiresAt != nil {
		expiresAt = sql.NullInt64{Int64: store.ClampUnix(in.ExpiresAt.Unix()), Valid: true}
	}
	tariffID := sql.NullInt64{}
	if t.ID != 0 {
		tariffID = sql.NullInt64{Int64: t.ID, Valid: true}
	}
	u, err := q.CreateUser(ctx, db.CreateUserParams{
		Name: strings.TrimSpace(in.Name), Contact: strings.TrimSpace(in.Contact), Note: in.Note, Tags: tags,
		TariffID: tariffID, TrafficLimit: t.TrafficLimit, DeviceLimit: t.DeviceLimit, SpeedLimit: t.SpeedLimit,
		IpLimit: t.IpLimit, ResetStrategy: t.ResetStrategy, PeriodDays: 30, PeriodStart: now,
		ExpiresAt:  expiresAt,
		BillingDay: t.BillingDay, SubToken: secure.Token(24), SlotID: sql.NullInt64{Int64: slot.ID, Valid: true}, CreatedAt: now, UpdatedAt: now,
		Source: source,
	})
	if err != nil {
		return u, err
	}
	if err := setDeviceMode(ctx, q, &u, t.DeviceMode, now); err != nil {
		return u, err
	}
	if t.ID != 0 {
		if err := ApplyTariffPools(ctx, q, u.ID, t.ID); err != nil {
			return u, err
		}
	}
	// An import's users bring their boost and their running term with them.
	if source == UserFromImport {
		return u, nil
	}
	if t.ID != 0 {
		if err := grantAutoBoostTx(ctx, q, u, DecodeTariffBoost(t.Boost), BoostTriggerCreate, time.Unix(now, 0)); err != nil {
			return u, err
		}
	}
	if in.ExpiresAt == nil {
		return u, s.applyCreateWait(ctx, q, u, t.ID, in.StartsOnConnect, time.Unix(now, 0))
	}
	return u, nil
}

func (s *Users) applyCreateWait(ctx context.Context, q *db.Queries, u db.User, tariffID int64, wait *bool, now time.Time) error {
	if !u.ExpiresAt.Valid {
		return nil
	}
	shouldWait := false
	if wait != nil {
		shouldWait = *wait
	} else if tariffID != 0 {
		tl, err := LoadTariffLifecycle(ctx, q, tariffID)
		if err != nil {
			return err
		}
		shouldWait = tl.StartOnConnect
	}
	if !shouldWait {
		return nil
	}
	return waitForConnection(ctx, q, u.ID, now)
}

// PurchaseInput is what a payment buys.
type PurchaseInput struct {
	// UserID is the subscription a renewal extends; 0, or one deleted since the invoice,
	// makes a new subscription named Name.
	UserID   int64
	TariffID int64
	// Term is the term bought, as it was when bought; invalid: the tariff's own.
	Term sql.NullInt64
	Name string
	// Contact, Note and Source go on a new subscription; empty: bought in the bot. A payment of a
	// kind of its own names itself (the trial, bought for a price).
	Contact string
	Note    string
	Source  string
	// TgID is the Telegram account that pays (for events.UserCreated).
	TgID int64
	// ResetTraffic: a renewal also starts a new traffic period (the payment buys a full
	// quota); off, the counter keeps running.
	ResetTraffic bool
	// KeepExtraDevices: devices bought on top of the tariff stay with a renewal of the same
	// tariff; off, or another tariff, they go with the term they were bought for.
	KeepExtraDevices bool
	// PaymentID is the payment that pays (0: none): what it carries over goes with it on a
	// refund.
	PaymentID int64
}

// Purchase applies a paid tariff on q's transaction, so the payment and its effect commit
// together. in.UserID 0 (or a user deleted since the invoice) makes a new subscription
// named in.Name. A renewal takes the tariff's limits, adds its term after the current one
// (from now when that already ended; what is left of another tariff's term is what it is
// worth on this one, carryOver) and turns the user on, one the admin switched off too:
// the buyer paid for the term, and the admin who wants someone out deletes the subscription
// or stops selling to them (decided 2026-10-11). A renewal that starts a new traffic period
// carries what the old one left into it, by the carry-over rules (carryInto).
// ErrNoSlots: refill and run again. The caller calls Changed after the commit.
func (s *Users) Purchase(ctx context.Context, q *db.Queries, in PurchaseInput) (u db.User, created bool, err error) {
	if in.UserID != 0 {
		u, err = q.GetUser(ctx, in.UserID)
	}
	if in.UserID == 0 || errors.Is(err, sql.ErrNoRows) {
		u, err = s.createTx(ctx, q, CreateInput{Name: in.Name, Contact: in.Contact, Note: cmp.Or(in.Note, "Telegram"), TariffID: in.TariffID,
			TermDays: in.Term, Source: cmp.Or(in.Source, UserFromBot), TgID: in.TgID}, true)
		return u, err == nil, err
	}
	if err != nil {
		return u, false, err
	}
	t, err := q.GetTariff(ctx, in.TariffID)
	if err != nil {
		return u, false, err
	}
	now := s.now()
	base := now
	if u.ExpiresAt.Valid && store.Time(u.ExpiresAt.Int64).After(now) {
		left := store.Time(u.ExpiresAt.Int64).Sub(now)
		// Another tariff: what is left is worth its price there (carryOver).
		if u.TariffID.Valid && u.TariffID.Int64 != t.ID {
			if left, err = carryOver(ctx, q, u.TariffID.Int64, t, termDays(t, in.Term), left); err != nil {
				return u, false, err
			}
		}
		base = now.Add(left)
	}
	// What the period leaves is counted on the user as it is, before the tariff's limit.
	var carried int64
	if in.ResetTraffic {
		if carried, err = carryInto(ctx, q, u, t); err != nil {
			return u, false, err
		}
	}
	trigger := BoostTriggerSwitch
	if u.TariffID.Valid && u.TariffID.Int64 == t.ID {
		trigger = BoostTriggerRenew
	}
	keep := in.KeepExtraDevices && u.TariffID.Valid && u.TariffID.Int64 == t.ID
	if u, err = takeTariff(ctx, q, u, t, tariffTake{base: base, days: termDays(t, in.Term), keepExtra: keep, turnOn: true}, now); err != nil {
		return u, false, err
	}
	if err := grantAutoBoostTx(ctx, q, u, DecodeTariffBoost(t.Boost), trigger, now); err != nil {
		return u, false, err
	}
	if !in.ResetTraffic {
		return u, false, nil
	}
	if err := StartPeriod(ctx, q, u.ID, now.Unix(), now); err != nil {
		return u, false, err
	}
	if u, err = q.GetUser(ctx, u.ID); err != nil {
		return u, false, err
	}
	return u, false, grantCarry(ctx, q, u, carried, in.PaymentID, now)
}

// UserParams is u as it is, to change some of it and write it back with UpdateUser: the
// one copy of the user's columns, so a column added to UpdateUser is not written as zero by
// a caller that forgot it.
func UserParams(u db.User, now int64) db.UpdateUserParams {
	return db.UpdateUserParams{Name: u.Name, Contact: u.Contact, Note: u.Note, Tags: u.Tags, Status: u.Status, TariffID: u.TariffID,
		TrafficLimit: u.TrafficLimit, DeviceLimit: u.DeviceLimit, SpeedLimit: u.SpeedLimit, IpLimit: u.IpLimit, Fup: u.Fup, Boost: u.Boost,
		ResetStrategy: u.ResetStrategy, PeriodDays: u.PeriodDays, PeriodStart: u.PeriodStart,
		ExpiresAt: u.ExpiresAt, Inbounds: u.Inbounds, BillingDay: u.BillingDay, UpdatedAt: now, ID: u.ID}
}

// CreateOn makes a user on q's transaction and applies p on top of the tariff's limits, so
// a user is there whole or not at all (an import: the old panel's limit, term and status
// come with the user). ErrNoSlots: RefillSlots, then run again. The caller calls Changed
// after the commit.
func (s *Users) CreateOn(ctx context.Context, q *db.Queries, in CreateInput, p Patch) (db.User, error) {
	u, err := s.createTx(ctx, q, in, false)
	if err != nil {
		return u, err
	}
	return s.updateOn(ctx, q, u.ID, p)
}

// Changed tells the nodes and the addons about users changed on a transaction of the caller's.
func (s *Users) Changed() {
	s.Told()
	s.changes.PoliciesChanged()
}

// Told wakes the addons that read the feed, after a transaction of the caller's that wrote to it.
func (s *Users) Told() { s.hub.Kick() }

func expiry(from, days int64) sql.NullInt64 {
	if days <= 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: store.ClampUnix(from + days*day), Valid: true}
}

func (s *Users) Get(ctx context.Context, id int64) (db.User, error) {
	u, err := s.st.Q.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// ResetTraffic starts a new traffic period now (see StartPeriod), or gives back an addon's traffic
// alone (resetGranted).
func (s *Users) ResetTraffic(ctx context.Context, id int64) (db.User, error) {
	err := s.st.Tx(ctx, func(q *db.Queries) error { return s.resetOn(ctx, q, id) })
	if err != nil {
		return db.User{}, err
	}
	s.Changed()
	return s.Get(ctx, id)
}

func (s *Users) resetOn(ctx context.Context, q *db.Queries, id int64) error {
	u, err := q.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	now := s.now()
	if !byAddon(ctx) {
		return StartPeriod(ctx, q, id, now.Unix(), now)
	}
	given, err := resetGranted(ctx, q, u, now)
	if err != nil {
		return err
	}
	return toldGranted(ctx, q, now, id, events.Granted{Bytes: given})
}

// Reissue gives the user a new slot and subscription token. The old credentials stop
// working at once: the old slot is burned and stays denied until it is purged.
func (s *Users) Reissue(ctx context.Context, id int64) (db.User, error) {
	return s.reissued(ctx, func(q *db.Queries) (db.User, error) {
		return s.reissueOn(ctx, q, id, s.now().Unix(), action.ByOr(ctx, action.Admin))
	})
}

// reissued commits reissue and tells the nodes. Nothing after the commit may fail: the old link is
// dead by then, and whoever is to send the new one to its owner must hear of it.
func (s *Users) reissued(ctx context.Context, reissue func(q *db.Queries) (db.User, error)) (db.User, error) {
	var u db.User
	run := func(q *db.Queries) (err error) {
		u, err = reissue(q)
		return err
	}
	if err := s.WithSlots(ctx, func() error { return s.st.Tx(ctx, run) }); err != nil {
		return db.User{}, err
	}
	s.hub.Kick()
	s.changes.PoliciesChanged()
	return u, nil
}

// reissueOn gives the user a new slot and token on q's transaction, tells the addons of it and gives
// the user as it is then; by is who asked. The caller tells the nodes.
func (s *Users) reissueOn(ctx context.Context, q *db.Queries, id, now int64, by action.Actor) (db.User, error) {
	u, err := q.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	if err != nil {
		return u, err
	}
	slot, err := q.TakeFreeSlot(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNoSlots
	}
	if err != nil {
		return u, err
	}
	if u.SlotID.Valid {
		if err := q.BurnSlot(ctx, db.BurnSlotParams{BurnedAt: sql.NullInt64{Int64: now, Valid: true}, ID: u.SlotID.Int64}); err != nil {
			return u, err
		}
	}
	// A new link: every bound device registers again with it.
	if err := burnDevices(ctx, q, id, now); err != nil {
		return u, err
	}
	// The old panel's links go too: a leaked one must not serve the new keys.
	if err := q.DeleteLegacySubTokensOf(ctx, id); err != nil {
		return u, err
	}
	if err := q.SetUserCredentials(ctx, db.SetUserCredentialsParams{SlotID: sql.NullInt64{Int64: slot.ID, Valid: true}, SubToken: secure.Token(24), UpdatedAt: now, ID: id}); err != nil {
		return u, err
	}
	if err := toldReissued(ctx, q, id, now, by); err != nil {
		return u, err
	}
	return q.GetUser(ctx, id)
}

func (s *Users) Delete(ctx context.Context, id int64) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error { return s.deleteOn(ctx, q, id) })
	if err == nil {
		s.changes.PoliciesChanged()
	}
	return err
}

func (s *Users) deleteOn(ctx context.Context, q *db.Queries, id int64) error {
	rows, err := q.LockUserRowsForDelete(ctx, []int64{id})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrNotFound
	}
	return deleteUsers(ctx, q, []int64{id}, s.now().Unix())
}

// deleteUsers deletes users on q's transaction. Their slots and those of their registered
// bound devices are burned: denied on the nodes until they are purged.
func deleteUsers(ctx context.Context, q *db.Queries, ids []int64, now int64) error {
	if err := q.BurnUsersSlots(ctx, db.BurnUsersSlotsParams{BurnedAt: sql.NullInt64{Int64: now, Valid: true}, Ids: ids}); err != nil {
		return err
	}
	if err := q.DeleteUsersBoundDevices(ctx, ids); err != nil {
		return err
	}
	if err := filters.DropAudience(ctx, q, filters.AudienceUsers, ids); err != nil {
		return err
	}
	return q.DeleteUsers(ctx, ids)
}

// EncodeTags is how labels are kept (users.tags, nodes.tags, inbounds.tags): trimmed, the
// empty ones dropped, as a JSON array.
func EncodeTags(tags []string) (string, error) {
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			clean = append(clean, t)
		}
	}
	raw, err := json.Marshal(clean)
	return string(raw), err
}

// HasTag: the labels raw (EncodeTags) hold tag, in any letter case.
func HasTag(raw, tag string) bool {
	tag = strings.TrimSpace(tag)
	return slices.ContainsFunc(model.DecodeTags(raw), func(t string) bool { return strings.EqualFold(t, tag) })
}

func DecodeInbounds(raw sql.NullString) []int64 {
	if !raw.Valid {
		return nil
	}
	var ids []int64
	_ = json.Unmarshal([]byte(raw.String), &ids)
	return ids
}
