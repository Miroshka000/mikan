package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// GrantRequests are the requests of an installation with what the admin answers them by (§4.8).
type GrantRequests struct {
	// Install is the installation with its grant in force, the slot current, as Grant.
	Install v3auth.Install
	// Manifest is the manifest of that grant's build, as its author signed it.
	Manifest []byte
	// Requests are the latest first, one a scope: of the scopes the grant holds or the admin did
	// not give, not of one an update dropped.
	Requests []v3auth.GrantRequest
}

// RequestScope keeps the request of iid for scope, an optional scope of its manifest the admin did
// not give, with what the addon says of it (§4.8), and gives how the request stands. A scope the
// grant holds is granted, and one the admin asked not to be asked for again stays so: neither
// writes anything. Another scope is v3auth.ErrNotOffered, and one the installation asked for less
// than 7 days ago an *v3auth.AskedTooSoonError. why is clean text (spec.CleanText).
func (s *Grants) RequestScope(ctx context.Context, q *db.Queries, iid, scope string, why manifest.Text) (v3auth.RequestState, error) {
	inst, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return "", err
	}
	if _, held := slots.current.Permissions[scope]; held {
		return v3auth.RequestGranted, nil
	}
	if !slices.Contains(slots.current.DeniedOptional, scope) {
		return "", v3auth.ErrNotOffered
	}
	now := s.now()
	last, err := q.GetAddonGrantRequest(ctx, db.GetAddonGrantRequestParams{Iid: iid, Scope: scope})
	switch {
	case errors.Is(err, sql.ErrNoRows): // the first request for it
	case err != nil:
		return "", fmt.Errorf("v3store: the request of %q for %s: %w", iid, scope, err)
	case last.Answer == string(v3auth.RequestNever):
		return v3auth.RequestNever, nil
	default:
		if wait := askAgainIn(time.Unix(last.RequestedAt, 0), now); wait > 0 {
			return "", &v3auth.AskedTooSoonError{Wait: wait}
		}
	}
	if why == nil {
		why = manifest.Text{} // the column takes no null
	}
	words, err := json.Marshal(why)
	if err != nil {
		return "", fmt.Errorf("v3store: the words of %q for %s: %w", iid, scope, err)
	}
	if err := q.PutAddonGrantRequest(ctx, db.PutAddonGrantRequestParams{Iid: iid, Scope: scope, Why: string(words), RequestedAt: now.Unix()}); err != nil {
		return "", fmt.Errorf("v3store: keep the request of %q for %s: %w", iid, scope, err)
	}
	details := map[string]any{"scope": scope, "actor": audit.AddonActor(iid), "addon_ref": inst.Ref, "addon_version": inst.Version}
	return v3auth.RequestPending, writeAudit(ctx, q, now, 0, "addon.grant_requested", iid, details)
}

// askAgainIn is how long an installation that asked for a scope at asked is to wait at now before
// it asks again, 0 for no longer. A request from the future is of a clock set back since, and
// holds nothing.
func askAgainIn(asked, now time.Time) time.Duration {
	if asked.After(now) {
		return 0
	}
	return max(0, v3auth.GrantRequestEvery-now.Sub(asked))
}

// RefuseRequest answers the request of iid for scope with no by the admin by (§4.8): denied, and
// the addon may ask again in its time, or never. He may answer again, as long as the grant does not
// hold the scope (v3auth.ErrNotOffered): narrowing takes that away. No request is v3auth.ErrNotFound.
func (s *Grants) RefuseRequest(ctx context.Context, q *db.Queries, iid, scope string, answer v3auth.RequestState, by int64) error {
	if answer != v3auth.RequestDenied && answer != v3auth.RequestNever {
		return fmt.Errorf("v3store: refuse the request of %q for %s: %q is no refusal", iid, scope, answer)
	}
	_, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return err
	}
	if _, held := slots.current.Permissions[scope]; held {
		return v3auth.ErrNotOffered
	}
	return s.answerRequest(ctx, q, iid, scope, answer, by)
}

// GrantRequest answers the request of iid for scope with yes: the raise c, which gives it (Raise,
// with its refusals), and the answer by c.By in one transaction. No request is v3auth.ErrNotFound:
// the admin gives a scope no one asked for by a change of the grant. While an approved update waits
// to take over (v3auth.GrantRecord.Waits) nothing is given (v3auth.ErrUpdateWaits), and the request
// waits on. The answer is the slot's rev.
func (s *Grants) GrantRequest(ctx context.Context, q *db.Queries, iid, scope string, c v3auth.Change) (int64, error) {
	if _, given := c.Permissions[scope]; !given {
		return 0, fmt.Errorf("v3store: grant the request of %q for %s: the change does not give it", iid, scope)
	}
	// The installation's row is locked before the request's, as everywhere (Grants).
	_, slots, err := lockGranted(ctx, q, iid)
	if err != nil {
		return 0, err
	}
	if slots.next.Waits() {
		return 0, v3auth.ErrUpdateWaits
	}
	if err := s.answerRequest(ctx, q, iid, scope, v3auth.RequestGranted, c.By); err != nil {
		return 0, err
	}
	return s.Raise(ctx, q, iid, c)
}

// answerRequest writes the answer of the admin by to the request of iid for scope with its line.
func (s *Grants) answerRequest(ctx context.Context, q *db.Queries, iid, scope string, answer v3auth.RequestState, by int64) error {
	now := s.now()
	n, err := q.AnswerAddonGrantRequest(ctx, db.AnswerAddonGrantRequestParams{Iid: iid, Scope: scope, Answer: string(answer), At: now.Unix(),
		AnsweredBy: nullID(by)})
	switch {
	case err != nil:
		return fmt.Errorf("v3store: answer the request of %q for %s: %w", iid, scope, err)
	case n == 0:
		return v3auth.ErrNotFound
	}
	return writeAudit(ctx, q, now, by, "addon.grant_request_answered", iid, map[string]any{"scope": scope, "answer": answer})
}

// Requests reads the requests of iid for the admin (GrantRequests); one that is removed, or without
// a grant, is v3auth.ErrNotFound. A grant that changes meanwhile takes another rev, which refuses
// the answer (v3auth.ErrStale).
func (s *Grants) Requests(ctx context.Context, q *db.Queries, iid string) (GrantRequests, error) {
	rows, err := q.GetAddonInstallV3(ctx, iid)
	if err != nil {
		return GrantRequests{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if len(rows) == 0 {
		return GrantRequests{}, v3auth.ErrNotFound
	}
	inst, slots, err := installOf(rows)
	if err != nil {
		return GrantRequests{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if slots.current == nil {
		return GrantRequests{}, v3auth.ErrNotFound
	}
	inst.Grant, inst.Next = slots.current, slots.next
	out := GrantRequests{Install: inst}
	if out.Manifest, err = q.GetAddonGrantManifest(ctx, slots.current.ManifestSHA256); err != nil {
		return GrantRequests{}, fmt.Errorf("v3store: the manifest of %q: %w", iid, err)
	}
	asked, err := q.ListAddonGrantRequests(ctx, iid)
	if err != nil {
		return GrantRequests{}, fmt.Errorf("v3store: the requests of %q: %w", iid, err)
	}
	for _, row := range asked {
		request, shown, err := requestOf(row, *slots.current)
		if err != nil {
			return GrantRequests{}, fmt.Errorf("v3store: the request of %q for %s: %w", iid, row.Scope, err)
		}
		if shown {
			out.Requests = append(out.Requests, request)
		}
	}
	return out, nil
}

// requestOf is the request of row as it stands by the grant g; shown is false for a scope g neither
// holds nor lacks by the admin's word. Whether the scope is granted g says, not the answer: given
// in another way it is, and taken away since the answer it is not.
func requestOf(row db.ListAddonGrantRequestsRow, g v3auth.GrantRecord) (request v3auth.GrantRequest, shown bool, err error) {
	request = v3auth.GrantRequest{Scope: row.Scope, State: v3auth.RequestState(row.Answer), RequestedAt: time.Unix(row.RequestedAt, 0),
		AnsweredAt: timeOf(row.AnsweredAt)}
	_, held := g.Permissions[row.Scope]
	switch {
	case held:
		request.State = v3auth.RequestGranted
	case !slices.Contains(g.DeniedOptional, row.Scope):
		return request, false, nil
	case request.State == v3auth.RequestGranted:
		request.State = v3auth.RequestDenied
	}
	if err := json.Unmarshal([]byte(row.Why), &request.Why); err != nil {
		return request, false, fmt.Errorf("why: %w", err)
	}
	return request, true, nil
}
