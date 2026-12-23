package api

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

type listUsersInput struct {
	State  string `query:"state" enum:"all,active,expiring,limited,expired,disabled,attention" default:"all" doc:"attention — исчерпан лимит, истекают и истекли, в этом порядке: одним запросом для обзора"`
	Query  string `query:"q" maxLength:"100" doc:"Поиск по имени, контакту, заметке и меткам. Оператору поддержки без показа подписчиков закрыт: 403 support_denied"`
	Folder string `query:"folder" maxLength:"20" default:"all" doc:"all — любая; none — вне папок; число — id папки"`
	Group  string `query:"group" maxLength:"20" default:"all" doc:"all — любая; none — ни в какой группе; число — id группы. Группа клиента — своя или его тарифа (effective_group_id)"`
	Source string `query:"source" enum:"all,admin,bot,web,trial,free,addon,import" default:"all" doc:"Откуда пользователь, см. source у пользователя"`
	Hidden string `query:"hidden" enum:"hide,show,only" default:"show" doc:"show — вместе со скрытыми (по умолчанию: скрытие касается только списка в панели); hide — без скрытых; only — только скрытые"`
	Sort   string `query:"sort" enum:"created,traffic,expiry,name" default:"created" doc:"Сортировка: created — по дате создания, traffic — по трафику за период, expiry — по дате окончания, name — по имени"`
	Order  string `query:"order" enum:"asc,desc" default:"desc" doc:"Направление сортировки: asc — по возрастанию, desc — по убыванию"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	Offset int    `query:"offset" minimum:"0" default:"0" doc:"Аддонам закрыто: их страницы — по cursor"`
	Cursor string `query:"cursor" maxLength:"200" doc:"Только аддонам: next_cursor прошлой страницы. Порядок у них всегда по id, новые сверху"`
}

type UserCounts struct {
	All      int `json:"all"`
	Active   int `json:"active"`
	Expiring int `json:"expiring"`
	Limited  int `json:"limited"`
	Expired  int `json:"expired"`
	Disabled int `json:"disabled"`
}

type listUsersOutput struct {
	Body struct {
		Items      []UserView `json:"items"`
		Total      int        `json:"total" doc:"Сколько подходит под фильтр"`
		NextCursor *string    `json:"next_cursor,omitempty" doc:"cursor следующей страницы, только аддонам; нет поля — страница последняя"`
		Counts     UserCounts `json:"counts" doc:"Пользователи по состояниям среди подходящих под папку, группу, источник и скрытых; состояние и поиск не учитываются. Только на первой странице (offset = 0), на следующих — нули"`
		// Each facet is counted with the other filters applied and its own left out, so a
		// chip says how many users it would show.
		FolderCounts map[string]int `json:"folder_counts" doc:"Пользователи по папкам (ключ — id папки, none — вне папок) среди подходящих под группу, источник и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		GroupCounts  map[string]int `json:"group_counts" doc:"Пользователи по группам (ключ — id группы, none — ни в какой) среди подходящих под папку, источник и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		SourceCounts map[string]int `json:"source_counts" doc:"Пользователи по источникам (admin, bot, web, trial, free, addon, import) среди подходящих под папку, группу и скрытых. Только на первой странице (offset = 0), на следующих — пустой объект"`
		UsersTotal   int            `json:"users_total" doc:"Все пользователи панели, как бы ни был задан фильтр. Только на первой странице (offset = 0), на следующих — 0"`
		HiddenTotal  int            `json:"hidden_total" doc:"Сколько из них скрыто. Только на первой странице (offset = 0), на следующих — 0"`
	}
}

// folderFilter is the list's folder parameter: any folder, none, or one folder.
type folderFilter struct {
	any bool
	id  sql.NullInt64 // invalid: no folder
}

// parseFolderFilter reads s; a bad one is refused at location.
func parseFolderFilter(s, location string) (folderFilter, error) {
	switch s {
	case "", "all":
		return folderFilter{any: true}, nil
	case "none":
		return folderFilter{}, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return folderFilter{}, fieldErrValue(location, "bad_folder", s)
	}
	return folderFilter{id: sql.NullInt64{Int64: id, Valid: true}}, nil
}

// has tells whether f takes the folder (or the group) id, 0 being none.
func (f folderFilter) has(id int64) bool {
	return f.any || f.id == sql.NullInt64{Int64: id, Valid: id != 0}
}

// facetKey is the key of a folder or a group in folder_counts and group_counts, 0 being none.
func facetKey(id int64) string {
	if id == 0 {
		return "none"
	}
	return strconv.FormatInt(id, 10)
}

// stateAttention lists what the overview asks the admin to look at: users out of traffic,
// then those about to expire, then the expired; one request instead of three.
const stateAttention = "attention"

// userFilter is the users list's filter, and what a bulk action by filter takes its users
// by: the same query on both sides (ListUserIDsMatching), so "the users that match" are the
// same users. PostgreSQL does the matching: a page reads its own users, not all of them.
type userFilter struct {
	state, source, hidden string
	query                 string // lowercased and trimmed; empty: no search
	search                userSearch
	folder                folderFilter
	// group is the group a user is in (its own, or its tariff's), read as the folder is.
	group folderFilter
}

// userSearch is what the search looks through besides the tags. Its total and the ids it
// finds tell whether the text is in a subscriber, however the answer is masked, so it looks
// through no field the caller may not see.
type userSearch struct {
	name bool // the name (class pii)
	// adminFields: contact, note and the values of the users' own fields (class admin).
	adminFields bool
}

// userFilterIn is what newUserFilter reads, every field as the list's parameter of its name.
type userFilterIn struct {
	State, Query, Folder, Group, Source, Hidden string
}

// newUserFilter reads a filter whose fields are at at ("query." for the list, "body.filter."
// for a bulk body); what is not given is the list's default. A search goes as far as the
// caller may see (searchOf).
func newUserFilter(ctx context.Context, at string, in userFilterIn) (userFilter, error) {
	f := userFilter{state: cmp.Or(in.State, "all"), source: cmp.Or(in.Source, "all"), hidden: cmp.Or(in.Hidden, "show"), query: strings.ToLower(strings.TrimSpace(in.Query))}
	var err error
	if f.query != "" {
		if f.search, err = searchOf(ctx); err != nil {
			return userFilter{}, err
		}
	}
	if f.folder, err = parseFolderFilter(in.Folder, at+"folder"); err != nil {
		return f, err
	}
	if f.group, err = parseFolderFilter(in.Group, at+"group"); err != nil {
		return f, fieldErrValue(at+"group", "bad_group", in.Group)
	}
	return f, nil
}

// searchOf is how far ctx's caller searches the users. An addon searches the tags, and the
// names when users:read opens pii, but never a field of class admin (spec §9.1,
// operations/users.yaml: list-users); an operator who may not see the subscribers does not
// search them; anyone else searches every field the list shows.
func searchOf(ctx context.Context) (userSearch, error) {
	if p, ok := v3auth.PrincipalOf(ctx); ok {
		return userSearch{name: !addonHidesPeople(p)}, nil
	}
	if hidesPeople(ctx) {
		return userSearch{}, peopleDenied(ctx)
	}
	return userSearch{name: true, adminFields: true}, nil
}

// states are the states f takes, nil for any: active takes the expiring too, attention its
// three.
func (f userFilter) states() []string {
	switch f.state {
	case "all":
		return nil
	case stateAttention:
		return []string{domain.StateLimited, domain.StateExpiring, domain.StateExpired}
	case domain.StateActive:
		return []string{domain.StateActive, domain.StateExpiring}
	}
	return []string{f.state}
}

// takesState tells whether f takes a user in state st.
func (f userFilter) takesState(st string) bool {
	s := f.states()
	return len(s) == 0 || slices.Contains(s, st)
}

// hiddenArg is f's hidden as the queries take it: NULL for any ("show"), else whether the
// user is hidden ("only"; "hide" takes the users that are not).
func (f userFilter) hiddenArg() sql.NullBool {
	if f.hidden == "show" {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: f.hidden == "only", Valid: true}
}

// takesHidden tells whether f takes a user that is hidden or not.
func (f userFilter) takesHidden(hidden bool) bool {
	h := f.hiddenArg()
	return !h.Valid || h.Bool == hidden
}

// sourceArg is f's source as the queries take it: NULL for any.
func (f userFilter) sourceArg() sql.NullString {
	if f.source == "all" {
		return sql.NullString{}
	}
	return sql.NullString{String: f.source, Valid: true}
}

// takesSource tells whether f takes a user from source.
func (f userFilter) takesSource(source string) bool {
	s := f.sourceArg()
	return !s.Valid || s.String == source
}

// matchArgs are CountUsersMatching's arguments: f at now.
func (f userFilter) matchArgs(now time.Time) db.CountUsersMatchingParams {
	return db.CountUsersMatchingParams{Now: now.Unix(), ExpiringWithin: domain.ExpiringWithin, Q: []byte(f.query),
		SearchName: f.search.name, SearchAdminFields: f.search.adminFields,
		AnyFolder: f.folder.any, FolderID: f.folder.id, AnyGroup: f.group.any, GroupID: f.group.id,
		Source: f.sourceArg(), Hidden: f.hiddenArg(), States: f.states()}
}

// pageArgs are ListUserIDsMatching's: f at now, limit users from offset on.
func (f userFilter) pageArgs(now time.Time, limit, offset int) db.ListUserIDsMatchingParams {
	a := f.matchArgs(now)
	return db.ListUserIDsMatchingParams{Now: a.Now, ExpiringWithin: a.ExpiringWithin, Q: a.Q,
		SearchName: a.SearchName, SearchAdminFields: a.SearchAdminFields,
		AnyFolder: a.AnyFolder, FolderID: a.FolderID, AnyGroup: a.AnyGroup, GroupID: a.GroupID,
		Source: a.Source, Hidden: a.Hidden, States: a.States,
		Attention: f.state == stateAttention, Lim: int64(limit), Off: int64(offset)}
}

// sortedArgs are ListUserIDsMatchingSorted's arguments: f at now, with its chosen sort.
func (f userFilter) sortedArgs(now time.Time, limit, offset int, sortBy, sortDir string) db.ListUserIDsMatchingSortedParams {
	a := f.matchArgs(now)
	return db.ListUserIDsMatchingSortedParams{Now: a.Now, ExpiringWithin: a.ExpiringWithin, Q: a.Q,
		SearchName: a.SearchName, SearchAdminFields: a.SearchAdminFields,
		AnyFolder: a.AnyFolder, FolderID: a.FolderID, AnyGroup: a.AnyGroup, GroupID: a.GroupID,
		Source: a.Source, Hidden: a.Hidden, States: a.States,
		Attention: f.state == stateAttention, SortBy: sortBy, SortDir: sortDir,
		Lim: int64(limit), Off: int64(offset)}
}

// defaultUserSort reports whether sort/order match the primary-key scan order (created desc).
func defaultUserSort(sortBy, sortDir string) bool {
	return (sortBy == "" || sortBy == "created") && (sortDir == "" || sortDir == "desc")
}

// matchingIDs are the ids of the users f matches now, up to limit of them: the users the
// list shows for it.
func (h *handlers) matchingIDs(ctx context.Context, f userFilter, limit int) ([]int64, error) {
	return h.d.Store.Q.ListUserIDsMatching(ctx, f.pageArgs(h.d.Now(), limit, 0))
}

// userFacets are the counts of the list's first page (listUsersOutput says what each counts).
type userFacets struct {
	counts                   UserCounts
	folders, groups, sources map[string]int
	users, hidden            int
	// matched is how many users f matches whole, but for its search, which is not counted by.
	matched int
}

// facets counts the users by f from one read of how many there are of each kind
// (CountUserFacets).
func (h *handlers) facets(ctx context.Context, f userFilter, now time.Time) (userFacets, error) {
	c := userFacets{folders: map[string]int{"none": 0}, groups: map[string]int{"none": 0}, sources: map[string]int{}}
	for _, o := range domain.UserOrigins {
		c.sources[o] = 0
	}
	folders, err := h.d.Store.Q.ListFolders(ctx)
	if err != nil {
		return c, err
	}
	for _, fo := range folders {
		c.folders[facetKey(fo.ID)] = 0
	}
	groups, err := h.d.Store.Q.ListGroups(ctx)
	if err != nil {
		return c, err
	}
	for _, g := range groups {
		c.groups[facetKey(g.ID)] = 0
	}
	kinds, err := h.d.Store.Q.CountUserFacets(ctx, db.CountUserFacetsParams{Now: now.Unix(), ExpiringWithin: domain.ExpiringWithin})
	if err != nil {
		return c, err
	}
	for _, k := range kinds {
		c.add(f, k)
	}
	return c, nil
}

// add counts the users of kind k into c: each count with the other parts of f and without
// its own, the states without the state and the search.
func (c *userFacets) add(f userFilter, k db.CountUserFacetsRow) {
	n := int(k.N)
	c.users += n
	if k.Hidden {
		c.hidden += n
	}
	okHidden, okFolder, okGroup, okSource := f.takesHidden(k.Hidden), f.folder.has(k.FolderID), f.group.has(k.GroupID), f.takesSource(k.Source)
	if okHidden && okGroup && okSource {
		c.folders[facetKey(k.FolderID)] += n
	}
	if okHidden && okFolder && okSource {
		c.groups[facetKey(k.GroupID)] += n
	}
	if okHidden && okFolder && okGroup {
		c.sources[k.Source] += n
	}
	if !okHidden || !okFolder || !okGroup || !okSource {
		return
	}
	c.counts.add(k.State, n)
	if f.takesState(k.State) {
		c.matched += n
	}
}

// add counts n users in state st: the expiring are active too.
func (c *UserCounts) add(st string, n int) {
	c.All += n
	switch st {
	case domain.StateActive:
		c.Active += n
	case domain.StateExpiring:
		c.Expiring += n
		c.Active += n
	case domain.StateLimited:
		c.Limited += n
	case domain.StateExpired:
		c.Expired += n
	case domain.StateDisabled:
		c.Disabled += n
	}
}

func (h *handlers) listUsers(ctx context.Context, in *listUsersInput) (*listUsersOutput, error) {
	f, err := newUserFilter(ctx, "query.", userFilterIn{State: in.State, Query: in.Query, Folder: in.Folder, Group: in.Group, Source: in.Source, Hidden: in.Hidden})
	if err != nil {
		return nil, err
	}
	sortBy, sortDir := cmp.Or(in.Sort, "created"), cmp.Or(in.Order, "desc")
	if opens, ok := v3auth.ListFilterOf(ctx); ok {
		// An addon pages by the id: another order would come back as this one, unsaid.
		if !defaultUserSort(sortBy, sortDir) {
			return nil, fieldErr("query.sort", "sort_not_for_addons")
		}
		return h.listOpenUsers(ctx, in, f, opens)
	}
	if err := adminPage(in.Cursor); err != nil {
		return nil, err
	}
	// An operator who may not see the subscribers does not learn their names by their order.
	if sortBy == "name" && hidesPeople(ctx) {
		sortBy = "created"
	}
	now := h.d.Now()
	var ids []int64
	if defaultUserSort(sortBy, sortDir) {
		ids, err = h.d.Store.Q.ListUserIDsMatching(ctx, f.pageArgs(now, in.Limit, in.Offset))
	} else {
		ids, err = h.d.Store.Q.ListUserIDsMatchingSorted(ctx, f.sortedArgs(now, in.Limit, in.Offset, sortBy, sortDir))
	}
	if err != nil {
		return nil, err
	}
	out := &listUsersOutput{}
	b := &out.Body
	// The counts are the first page's: the pages after it come as the admin scrolls, and each
	// would read every user again for the same numbers.
	var c *userFacets
	if in.Offset == 0 {
		fc, err := h.facets(ctx, f, now)
		if err != nil {
			return nil, err
		}
		c = &fc
	}
	out.showFacets(c)
	if b.Total, err = h.listTotal(ctx, f, now, in, len(ids), c); err != nil {
		return nil, err
	}
	if b.Items, err = h.pageViews(ctx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// showFacets puts the counts of the first page into the answer; nil: there are none, so zeros.
func (o *listUsersOutput) showFacets(c *userFacets) {
	if c == nil {
		c = &userFacets{folders: map[string]int{}, groups: map[string]int{}, sources: map[string]int{}}
	}
	b := &o.Body
	b.Counts, b.FolderCounts, b.GroupCounts, b.SourceCounts, b.UsersTotal, b.HiddenTotal = c.counts, c.folders, c.groups, c.sources, c.users, c.hidden
}

// listOpenUsers is the list for an addon: the users f matches among those its grant opens, by the id
// with a cursor. The facets count the whole panel, so only a grant of all gets them.
func (h *handlers) listOpenUsers(ctx context.Context, in *listUsersInput, f userFilter, opens v3auth.ListFilter) (*listUsersOutput, error) {
	page, err := addonPage(ctx, "list-users", pageQuery{cursor: in.Cursor, limit: in.Limit, offset: in.Offset})
	if err != nil {
		return nil, err
	}
	now := h.d.Now()
	found, err := h.d.Store.Q.ListOpenUsers(ctx, openUsersArgs(v3store.OpenUsersOf(opens, now), f, page))
	if err != nil {
		return nil, err
	}
	ids, next := page.cut(found.Ids)
	out := &listUsersOutput{}
	out.Body.Total, out.Body.NextCursor = int(found.Total), next
	var c *userFacets
	if opens.All && in.Cursor == "" {
		fc, err := h.facets(ctx, f, now)
		if err != nil {
			return nil, err
		}
		c = &fc
	}
	out.showFacets(c)
	if out.Body.Items, err = h.pageViews(ctx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// listTotal is how many users f matches: a page short of its limit tells it, so do the first
// page's counts when there is no search (c); else they are counted.
func (h *handlers) listTotal(ctx context.Context, f userFilter, now time.Time, in *listUsersInput, page int, c *userFacets) (int, error) {
	switch {
	case page < in.Limit && (page > 0 || in.Offset == 0):
		return in.Offset + page, nil
	case c != nil && f.query == "":
		return c.matched, nil
	}
	n, err := h.d.Store.Q.CountUsersMatching(ctx, f.matchArgs(now))
	return int(n), err
}

// pageViews are the users of ids as the list shows them, in the order of ids; a user deleted
// since the ids were read is left out.
func (h *handlers) pageViews(ctx context.Context, ids []int64) ([]UserView, error) {
	views := make([]UserView, 0, len(ids))
	if len(ids) == 0 {
		return views, nil
	}
	users, err := h.d.Store.Q.ListUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	names, err := h.userSlots(ctx, ids)
	if err != nil {
		return nil, err
	}
	bound, err := h.boundOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	grants, err := domain.GrantsLeftOf(ctx, h.d.Store.Q, ids, h.d.Now())
	if err != nil {
		return nil, err
	}
	env, err := h.userEnv(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.lifecycleOf(ctx, &env, ids); err != nil {
		return nil, err
	}
	if err := h.groupsOf(ctx, &env, ids); err != nil {
		return nil, err
	}
	if env.fields, err = h.fieldsOfPage(ctx, ids); err != nil {
		return nil, err
	}
	if env.accounts, err = h.accountsOfUsers(ctx, ids); err != nil {
		return nil, err
	}
	byID := make(map[int64]db.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	for _, id := range ids {
		if u, ok := byID[id]; ok {
			views = append(views, h.viewUser(u, names[id], bound[id], grants, env))
		}
	}
	return views, nil
}

// boundOf is how many devices are bound to each of the users of ids.
func (h *handlers) boundOf(ctx context.Context, ids []int64) (map[int64]int64, error) {
	counts, err := h.d.Store.Q.CountBoundDevicesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	bound := make(map[int64]int64, len(counts))
	for _, c := range counts {
		bound[c.UserID] = c.N
	}
	return bound, nil
}
