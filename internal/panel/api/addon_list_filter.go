package api

import (
	"context"
	"encoding/base64"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// The lists of the contract as an addon reads them (spec §4.7, §6.8): the middleware offers the
// handler what the grant opens (v3auth.ListFilterOf), the handler puts it into its SQL and gives
// the list by pages from the newest id down.

// listsObjects: a call of the operation reaches objects at large, of which the grant may open some.
// all is let through with every object alone and none reaches no object (Decide, §4.7).
func listsObjects(kind addonauth.ListKind) bool {
	return kind != "" && kind != addonauth.ListsAll && kind != addonauth.ListsNone
}

// withListFilter is ctx with what the grant of p opens of the list its operation gives, for the
// handler to take.
func (h *handlers) withListFilter(ctx huma.Context, p v3auth.Principal, mark addonauth.Mark) (huma.Context, error) {
	if !listsObjects(mark.Lists) {
		return ctx, nil
	}
	f, err := h.d.AddonGate.Objects.ListFilter(ctx.Context(), p, mark.Scope)
	if err != nil {
		return ctx, err
	}
	return huma.WithContext(ctx, v3auth.WithListFilter(ctx.Context(), f)), nil
}

// refuseUnfiltered answers 500 in place of a success whose handler did not take the filter of the
// grant: a filter forgotten shows no one every object. true: the request is answered.
func (h *handlers) refuseUnfiltered(ctx huma.Context, status int) bool {
	if status >= http.StatusMultipleChoices || !v3auth.ListFilterMissed(ctx.Context()) {
		return false
	}
	h.d.Log.Error("addon list not filtered by the grant", "op", ctx.Operation().OperationID)
	_ = huma.WriteErr(h.api, ctx, http.StatusInternalServerError, "internal error")
	return true
}

// pageQuery is how a request asks for a page of a list.
type pageQuery struct {
	cursor        string
	limit, offset int
}

// listPage is a page of a list for an addon: up to limit objects by the id, the newest first, from
// below the id before.
type listPage struct {
	list, iid string
	before    int64
	limit     int
}

// addonPage reads the page of list an addon asks for. An offset is the admin's alone: what is made
// or deleted between two pages would move it (§6.8).
func addonPage(ctx context.Context, list string, q pageQuery) (listPage, error) {
	if q.offset != 0 {
		return listPage{}, fieldErr("query.offset", "offset_not_for_addons")
	}
	p, _ := v3auth.PrincipalOf(ctx)
	page := listPage{list: list, iid: p.IID, before: math.MaxInt64, limit: q.limit}
	if q.cursor == "" {
		return page, nil
	}
	before, ok := page.after(q.cursor)
	if !ok {
		return listPage{}, badCursor()
	}
	page.before = before
	return page, nil
}

// adminPage refuses a cursor to anyone but an addon: the admin's lists go by offset, and one that
// was passed over in silence would give the first page for ever.
func adminPage(cursor string) error {
	if cursor != "" {
		return badCursor()
	}
	return nil
}

func badCursor() error { return fieldErr("query.cursor", "bad_cursor") }

// fetch is how many ids to read for the page: one more than it holds tells whether another follows.
func (p listPage) fetch() int64 { return int64(p.limit) + 1 }

// cut is the page of the ids read for it (fetch) and the cursor of the next one, nil for the last.
func (p listPage) cut(ids []int64) ([]int64, *string) {
	if len(ids) <= p.limit {
		return ids, nil
	}
	ids = ids[:p.limit]
	next := base64.RawURLEncoding.EncodeToString([]byte(p.owner() + strconv.FormatInt(ids[len(ids)-1], 10)))
	return ids, &next
}

// owner begins the cursors of the list and the installation: one of another list or another
// installation is no cursor here.
func (p listPage) owner() string { return p.list + "|" + p.iid + "|" }

// after is the id cursor goes on from; false for what cut did not make for this list.
func (p listPage) after(cursor string) (int64, bool) {
	text, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil {
		return 0, false
	}
	raw, ok := strings.CutPrefix(string(text), p.owner())
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

// openUsersArgs are ListOpenUsers's: the page of the open users that f matches.
func openUsersArgs(o v3store.OpenUsers, f userFilter, page listPage) db.ListOpenUsersParams {
	return db.ListOpenUsersParams{
		AllUsers: o.All, OwnIid: o.OwnIID, ContactsIid: o.ContactsIID, ContactsSince: o.ContactsSince, BySegment: o.BySegment,
		Tariffs: o.Tariffs, Groups: o.Groups, Folders: o.Folders, Tags: o.Tags, SegmentStates: o.States, Annotations: o.Annotations, Now: o.Now, ExpiringWithin: o.ExpiringWithinSeconds,
		Q: []byte(f.query), SearchName: f.search.name, AnyFolder: f.folder.any, FolderID: f.folder.id, AnyGroup: f.group.any, GroupID: f.group.id,
		Source: f.sourceArg(), Hidden: f.hiddenArg(), States: f.states(), Before: page.before, Lim: page.fetch(),
	}
}

// openUsersOf are those of ids that exist and f opens, by the id.
func (h *handlers) openUsersOf(ctx context.Context, f v3auth.ListFilter, ids []int64) ([]int64, error) {
	o := v3store.OpenUsersOf(f, h.d.Now())
	return h.d.Store.Q.ListOpenUsersOf(ctx, db.ListOpenUsersOfParams{
		AllUsers: o.All, OwnIid: o.OwnIID, ContactsIid: o.ContactsIID, ContactsSince: o.ContactsSince, BySegment: o.BySegment,
		Tariffs: o.Tariffs, Groups: o.Groups, Folders: o.Folders, Tags: o.Tags, SegmentStates: o.States, Annotations: o.Annotations, Now: o.Now, ExpiringWithin: o.ExpiringWithinSeconds,
		Ids: ids,
	})
}

// openPlaces is how many of the users f opens each folder and each group hold; a place with none of
// them is not in it.
func (h *handlers) openPlaces(ctx context.Context, f v3auth.ListFilter) (folders map[int64]int, groups map[int64]db.CountGroupUsersRow, err error) {
	o := v3store.OpenUsersOf(f, h.d.Now())
	rows, err := h.d.Store.Q.CountOpenUsersByPlace(ctx, db.CountOpenUsersByPlaceParams{
		AllUsers: o.All, OwnIid: o.OwnIID, ContactsIid: o.ContactsIID, ContactsSince: o.ContactsSince, BySegment: o.BySegment,
		Tariffs: o.Tariffs, Groups: o.Groups, Folders: o.Folders, Tags: o.Tags, SegmentStates: o.States, Annotations: o.Annotations, Now: o.Now, ExpiringWithin: o.ExpiringWithinSeconds,
	})
	if err != nil {
		return nil, nil, err
	}
	folders, groups = map[int64]int{}, map[int64]db.CountGroupUsersRow{}
	for _, r := range rows {
		if r.FolderID != 0 {
			folders[r.FolderID] += int(r.N)
		}
		if r.GroupID != 0 {
			g := groups[r.GroupID]
			g.GroupID, g.N = r.GroupID, g.N+r.N
			if r.OwnGroup {
				g.Own += r.N
			}
			groups[r.GroupID] = g
		}
	}
	return folders, groups, nil
}
