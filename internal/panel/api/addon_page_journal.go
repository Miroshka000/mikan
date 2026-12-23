package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The calls of the addons' pages in the journal, where a support operator made them. How often a page
// calls and what it names its methods is up to its author, and a page left open calls for as long as
// the access lasts: a line for each call would bury what the operator himself did. So the calls of one
// method within a minute are one line with their number.

const (
	pageCallAction = "addon.page_call"
	// pageCallLine is how long a line takes the calls after its first.
	pageCallLine = time.Minute
	// pageCallMethodsMax bounds the lines an operator's calls of one addon start within pageCallLine:
	// the methods past it share the line of otherMethods, which is no method's name.
	pageCallMethodsMax = 20
	otherMethods       = "*"
	// pageCallsShown is how many methods the grant's card holds.
	pageCallsShown = 100
)

// pageCallOf is whose calls of what a line counts.
type pageCallOf struct {
	Actor  string `json:"actor"`
	Page   string `json:"page"`
	Method string `json:"method"`
}

// pageCallDetails are the details of a line; CountSupportPageCall writes the two numbers anew at the
// end of them.
type pageCallDetails struct {
	pageCallOf
	Calls  int64 `json:"calls"`
	LastAt int64 `json:"last_at"`
}

// AddonPageCalls are the calls of a method of an addon's page an operator made under a grant.
type AddonPageCalls struct {
	IID    string    `json:"iid" doc:"Установка аддона"`
	Page   string    `json:"page"`
	Method string    `json:"method" doc:"Метод, как его назвала страница; * — остальные: страница вызвала больше 20 разных за минуту"`
	Calls  int64     `json:"calls" doc:"Сколько было вызовов"`
	LastAt time.Time `json:"last_at" doc:"Когда был последний"`
}

// journalOperatorCall writes an operator's call into the journal before the addon gets it: who called
// which method of which page, never the params. A call the journal does not take is not made, as an
// operator acts through the addon where no other line would name him.
func (h *handlers) journalOperatorCall(ctx context.Context, in *addonPageCallInput) error {
	actor, operator := supportActor(ctx)
	if !operator {
		return nil
	}
	of := pageCallOf{Actor: actor, Page: in.Page, Method: in.Body.Method}
	if counted, err := h.countPageCall(ctx, in.IID, of); counted || err != nil {
		return err
	}
	now := h.d.Now()
	// Calls at the same moment may start a few lines past the bound: each is counted all the same.
	started, err := h.d.Store.Q.SupportPageCallLines(ctx, db.SupportPageCallLinesParams{Since: now.Add(-pageCallLine).Unix(), Iid: in.IID, Actor: actor})
	if err != nil {
		return err
	}
	if started >= pageCallMethodsMax {
		of.Method = otherMethods
		if counted, err := h.countPageCall(ctx, in.IID, of); counted || err != nil {
			return err
		}
	}
	return audit.Write(ctx, h.d.Store.Q, now, audit.Entry{Action: pageCallAction, TargetType: "addon", TargetID: in.IID, IP: clientOf(ctx).IP,
		Details: pageCallDetails{pageCallOf: of, Calls: 1, LastAt: now.Unix()}})
}

// countPageCall counts a call in the line of its kind the last minute began, from the same address;
// false without one.
func (h *handlers) countPageCall(ctx context.Context, iid string, of pageCallOf) (bool, error) {
	head, err := json.Marshal(of)
	if err != nil {
		return false, err
	}
	now := h.d.Now()
	n, err := h.d.Store.Q.CountSupportPageCall(ctx, db.CountSupportPageCallParams{Head: strings.TrimSuffix(string(head), "}") + ",", Now: now.Unix(),
		Since: now.Add(-pageCallLine).Unix(), Iid: iid, Ip: clientOf(ctx).IP})
	return n > 0, err
}

// supportPageCalls are the calls of the addons' pages under the grant, the latest first, never nil.
func (h *handlers) supportPageCalls(ctx context.Context, grantID int64) ([]AddonPageCalls, error) {
	rows, err := h.d.Store.Q.SupportPageCalls(ctx, db.SupportPageCallsParams{GrantID: strconv.FormatInt(grantID, 10), Lim: pageCallsShown})
	if err != nil {
		return nil, err
	}
	calls := make([]AddonPageCalls, 0, len(rows))
	for _, r := range rows {
		calls = append(calls, AddonPageCalls{IID: r.Iid, Page: r.Page, Method: r.Method, Calls: r.Calls, LastAt: store.Time(r.LastAt)})
	}
	return calls, nil
}
