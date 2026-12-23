package proxy

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

const (
	scopeHolder    = "bot:holder"
	budgetMessages = "messages_per_day"
)

// Meter is Usage by the limits of §8.2. All its fields are required.
type Meter struct {
	Credits *holder.Credits
	Limits  v3auth.RateLimiter
	Budgets v3auth.BudgetStore
	Q       *db.Queries
	// Exhausted is told of each call a budget is used up for (api.AddonGate.Exhausted).
	Exhausted func(ctx context.Context, s v3auth.BudgetSpend)
	Uses      *holder.Uses
	Now       func() time.Time
}

var _ Usage = (*Meter)(nil)

// Count implements Usage. A call of the Bot API is counted against the holder's whole rate as it comes
// (api.AddonGate.BotCaller), so what is left here is the rate of an installation.
func (m *Meter) Count(p v3auth.Principal, t Target) (Pass, error) {
	if source, given := m.Credits.TakeByChat(p.IID, t.Chat, t.CallbackQuery); given {
		if source == v3auth.InteractionNotice {
			return Pass{Level: LevelNotice, Given: true}, nil
		}
		return Pass{Level: LevelReply, Given: true}, nil
	}
	if limit, wait := m.Limits.AllowUngiven(p.IID, p.Epoch, m.Now()); limit != "" {
		return Pass{}, refusalOf(v3auth.RateLimitedProblem(limit, spec.LangEn), wait)
	}
	return Pass{Level: LevelBulk}, nil
}

// Spend implements Usage. A post in a granted chat always costs of the budget of bot:chats, a message to
// a subscriber of that of bot:holder unless it was given.
func (m *Meter) Spend(ctx context.Context, p v3auth.Principal, t Target, pass Pass) (func(context.Context) error, error) {
	scope := scopeHolder
	if t.Kind == rules.Granted {
		scope = scopeChats
	}
	if t.Makes == 0 || scope == scopeHolder && pass.Given {
		return nil, nil
	}
	now := m.Now()
	s := v3auth.SpendOf(p, scope, budgetMessages, int64(t.Makes), now)
	refused := v3auth.NewProblem(addonauth.CodeBudgetExhausted, spec.LangEn).WithValue(budgetMessages)
	if s.Amount > s.Limit {
		refused.Status = http.StatusForbidden // no window ever fits it
		return nil, refusalOf(refused, 0)
	}
	fits, err := m.Budgets.Spend(ctx, m.Q, s)
	if err != nil {
		return nil, err
	}
	if !fits {
		m.Exhausted(ctx, s)
		return nil, refusalOf(refused, s.WindowEnd().Sub(now))
	}
	return func(ctx context.Context) error { return m.Budgets.Refund(ctx, m.Q, s) }, nil
}

// Done implements Usage.
func (m *Meter) Done(iid string, t Target, status int, code addonauth.Code) {
	switch {
	case code != "":
		m.Uses.Add(iid, holder.UseRefused(string(code)), 1)
	case status >= http.StatusBadRequest:
		m.Uses.Add(iid, holder.UseRefused(strconv.Itoa(status)), 1)
	case t.Makes > 0:
		m.Uses.Add(iid, holder.UseSent, t.Makes)
	case strings.HasPrefix(t.Method, "edit"):
		m.Uses.Add(iid, holder.UseEdited, 1)
	case strings.HasPrefix(t.Method, "deleteMessage"):
		m.Uses.Add(iid, holder.UseDeleted, len(t.Messages))
	}
}
