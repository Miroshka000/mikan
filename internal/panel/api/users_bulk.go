package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
)

type bulkInput struct {
	Body struct {
		IDs    []int64     `json:"ids,omitempty" maxItems:"1000" doc:"Пользователи по id; задаётся либо ids, либо filter"`
		Filter *BulkFilter `json:"filter,omitempty" doc:"Все, кто подходит под фильтр списка пользователей (те же параметры и тот же смысл, что у GET /users), сколько бы их ни было; задаётся либо ids, либо filter"`
		Expect string      `json:"expect,omitempty" pattern:"^[0-9a-f]{64}$" doc:"Только с filter, и для действия обязательно: digest из предпросмотра с тем же filter. Если под фильтр сейчас подходят не ровно те же пользователи (другое число или хоть один другой) — 409 filter_changed, и ничего не сделано. Предпросмотр его значение не проверяет"`
		Action string      `json:"action" enum:"extend,reset,disable,enable,delete,hide,unhide,move,group" doc:"hide и unhide прячут пользователей из списка и возвращают, move кладёт в папку: ни то ни другое не меняет доступ. group даёт клиентам свою группу: от неё зависят серверы и адреса, которые они видят"`
		Days   int64       `json:"days,omitempty" minimum:"0" maximum:"3650" doc:"Для extend; не задано — на один период: до следующего дня оплаты или на 30 дней"`
		Folder int64       `json:"folder_id,omitempty" minimum:"0" doc:"Для move: папка; 0 или не задано — убрать из папок"`
		Group  int64       `json:"group_id,omitempty" minimum:"0" doc:"Для group: группа; 0 или не задано — убрать свою группу, клиенты вернутся в группы своих тарифов"`
	}
}

// BulkFilter is the users list's filter (listUsersInput without the page) in a bulk body.
type BulkFilter struct {
	State  string `json:"state,omitempty" enum:"all,active,expiring,limited,expired,disabled,attention" default:"all"`
	Query  string `json:"q,omitempty" maxLength:"100" doc:"Оператору поддержки без показа подписчиков закрыт: 403 support_denied"`
	Folder string `json:"folder,omitempty" maxLength:"20" default:"all" doc:"all — любая; none — вне папок; число — id папки"`
	Group  string `json:"group,omitempty" maxLength:"20" default:"all" doc:"all — любая; none — ни в какой группе; число — id группы (своей или тарифа)"`
	Source string `json:"source,omitempty" enum:"all,admin,bot,web,trial,free,addon,import" default:"all"`
	Hidden string `json:"hidden,omitempty" enum:"hide,show,only" default:"show" doc:"Как у списка: по умолчанию вместе со скрытыми"`
}

type bulkOutput struct {
	Body struct {
		Affected int `json:"affected"`
	}
}

// BulkSample is one of the users a bulk action would change, as it is and what changes.
type BulkSample struct {
	UserID       int64      `json:"user_id"`
	UserName     string     `json:"user_name"`
	State        string     `json:"state" enum:"active,expiring,limited,expired,disabled"`
	ExpiresAt    *time.Time `json:"expires_at"`
	ExpiresAfter *time.Time `json:"expires_after,omitempty" doc:"extend: новый конец срока"`
	Used         int64      `json:"used" doc:"Израсходовано за период: reset начинает период заново"`
	FolderID     *int64     `json:"folder_id"`
	GroupID      *int64     `json:"group_id" doc:"Только для group: своя группа клиента сейчас"`
}

// BulkAtStake is what the users a deletion reaches hold, as the removal of the inactive
// counts it: what a deletion takes with them.
type BulkAtStake struct {
	Active      int `json:"active" doc:"Ещё работают: срок и трафик не кончились, не отключены"`
	WithBalance int `json:"with_balance" doc:"С деньгами на балансе привязанного аккаунта"`
	Paying      int `json:"paying" doc:"С платежом, который ещё не применён, или пополнением на проверке"`
	Granted     int `json:"granted" doc:"С действующими пакетами трафика"`
}

type bulkPreviewOutput struct {
	Body struct {
		Requested int          `json:"requested" doc:"Сколько разных пользователей в запросе"`
		Found     int          `json:"found" doc:"Сколько из них есть: к ним действие и применится (affected)"`
		Missing   int          `json:"missing" doc:"Сколько уже удалены"`
		Changed   int          `json:"changed" doc:"Скольких действие изменит"`
		Unchanged int          `json:"unchanged" doc:"Сколько уже такие: например, уже отключены"`
		Sample    []BulkSample `json:"sample" doc:"Первые 10 изменяемых, по id"`
		AtStake   *BulkAtStake `json:"at_stake,omitempty" doc:"Только для delete: что удалится вместе с пользователями"`
		Digest    string       `json:"digest,omitempty" doc:"Только с filter: SHA-256 (hex) списка id подходящих пользователей по возрастанию через запятую; его передают в действие как expect"`
	}
}

// bulkOpt is what the action of in needs besides the users.
func bulkOpt(in *bulkInput) domain.BulkOpt {
	opt := domain.BulkOpt{Days: in.Body.Days}
	if in.Body.Action == domain.BulkMove && in.Body.Folder > 0 {
		opt.Folder = &in.Body.Folder
	}
	if in.Body.Action == domain.BulkGroup && in.Body.Group > 0 {
		opt.Group = &in.Body.Group
	}
	return opt
}

// maxBulkFilterUsers is how many users a bulk action by filter may reach: one transaction
// locks them all, and a filter that takes more is narrowed (a var for the tests).
var maxBulkFilterUsers = 20000

// bulkTargets are the users the body names: its ids, or the users its filter matches now
// (the list's own filter, so they are the users the list shows for it). One of the two;
// expect goes with a filter only.
func (h *handlers) bulkTargets(ctx context.Context, in *bulkInput) ([]int64, error) {
	b := &in.Body
	switch {
	case b.Filter != nil && len(b.IDs) > 0:
		return nil, fieldErr("body.filter", "ids_or_filter")
	case b.Filter == nil && len(b.IDs) == 0:
		return nil, fieldErr("body.ids", "ids_or_filter")
	case b.Filter == nil && b.Expect != "":
		return nil, fieldErr("body.expect", "expect_with_ids")
	case b.Filter == nil:
		return b.IDs, nil
	}
	f := b.Filter
	uf, err := newUserFilter(ctx, "body.filter.", userFilterIn{State: f.State, Query: f.Query, Folder: f.Folder, Group: f.Group, Source: f.Source, Hidden: f.Hidden})
	if err != nil {
		return nil, err
	}
	// One past the limit is enough to tell a filter that takes too many.
	ids, err := h.matchingIDs(ctx, uf, maxBulkFilterUsers+1)
	if err == nil && len(ids) > maxBulkFilterUsers {
		return nil, fieldErrValue("body.filter", "too_many_users", maxBulkFilterUsers)
	}
	return ids, err
}

// bulkDigest names a set of users: the SHA-256 of their ids in order, comma-separated. The
// preview by filter gives it, the action is done only to the set it names.
func bulkDigest(ids []int64) string {
	var b strings.Builder
	for i, id := range slices.Sorted(slices.Values(ids)) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// bulkPreview is what bulkUsers would do with the same body, done by nothing: the admin
// confirms what they see. A folder named is checked as the action checks it.
func (h *handlers) bulkPreview(ctx context.Context, in *bulkInput) (*bulkPreviewOutput, error) {
	ids, err := h.bulkTargets(ctx, in)
	if err != nil {
		return nil, err
	}
	opt := bulkOpt(in)
	if opt.Folder != nil {
		if _, err := h.d.Store.Q.GetFolder(ctx, *opt.Folder); errors.Is(err, sql.ErrNoRows) {
			return nil, fieldErr("body.folder_id", "folder_not_found")
		} else if err != nil {
			return nil, err
		}
	}
	if opt.Group != nil {
		if _, err := h.d.Store.Q.GetGroup(ctx, *opt.Group); errors.Is(err, sql.ErrNoRows) {
			return nil, fieldErr("body.group_id", "group_not_found")
		} else if err != nil {
			return nil, err
		}
	}
	plan, err := h.d.Users.BulkPlan(ctx, ids, in.Body.Action, opt)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &bulkPreviewOutput{}
	b := &out.Body
	b.Requested, b.Found, b.Missing, b.Changed, b.Unchanged = plan.Asked, plan.Found, plan.Asked-plan.Found, plan.Changed, plan.Found-plan.Changed
	b.Sample = make([]BulkSample, 0, len(plan.Sample))
	for _, c := range plan.Sample {
		s := BulkSample{UserID: c.User.ID, UserName: c.User.Name, State: c.State, ExpiresAt: store.TimePtr(c.User.ExpiresAt),
			Used: c.User.UsedUp + c.User.UsedDown, FolderID: store.Int64Ptr(c.User.FolderID)}
		if c.Group != 0 {
			s.GroupID = &c.Group
		}
		if in.Body.Action == domain.BulkExtend {
			s.ExpiresAfter = store.TimePtr(c.Expires)
		}
		b.Sample = append(b.Sample, s)
	}
	if plan.AtStake != nil {
		b.AtStake = &BulkAtStake{Active: plan.Active, WithBalance: int(plan.AtStake.WithBalance), Paying: int(plan.AtStake.Paying), Granted: int(plan.AtStake.Granted)}
	}
	if in.Body.Filter != nil {
		b.Digest = bulkDigest(ids)
	}
	return out, nil
}

func (h *handlers) bulkUsers(ctx context.Context, in *bulkInput) (*bulkOutput, error) {
	// By filter, the admin confirmed the set the preview named: without it nothing is done (a
	// bare filter would reach whoever matches, unseen), and another set now (users came, went
	// or changed since the preview) is asked again rather than done to users nobody counted.
	if in.Body.Filter != nil && in.Body.Expect == "" {
		return nil, fieldErr("body.expect", "expect_required")
	}
	ids, err := h.bulkTargets(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.Body.Filter != nil && bulkDigest(ids) != in.Body.Expect {
		return nil, huma.Error409Conflict("filter_changed")
	}
	// One transaction for the list: it is applied whole or not at all.
	opt := bulkOpt(in)
	details := map[string]any{"requested": len(ids)}
	if f := in.Body.Filter; f != nil {
		details["filter"] = f
	}
	if opt.Folder != nil {
		details["folder"] = *opt.Folder
	}
	if opt.Group != nil {
		details["group"] = *opt.Group
	}
	n, err := h.d.Users.Bulk(ctx, ids, in.Body.Action, opt)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &bulkOutput{}
	out.Body.Affected = n
	details["count"] = n
	h.audit(ctx, sessionOf(ctx).AdminID, "user.bulk_"+in.Body.Action, "user", "", details)
	return out, nil
}
