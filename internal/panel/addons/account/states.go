package account

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// GrantsLeft is what is left of the traffic packages of a subscription.
type GrantsLeft struct {
	Main  int64      `json:"main" doc:"Байты пакетов основного трафика"`
	Pools []PoolLeft `json:"pools" doc:"По группе серверов со своим лимитом"`
}

// PoolLeft is what is left of the packages of a server group.
type PoolLeft struct {
	Name string `json:"name"`
	Left int64  `json:"left"`
}

// When an unbound device takes a place again (UnbindState.Returns).
const (
	returnsAtOnce  = "at_once"
	returnsLater   = "later"
	returnsByAdmin = "by_admin"
)

// UnbindState is whether the subscriber may unbind a device now.
type UnbindState struct {
	Enabled     bool       `json:"enabled" doc:"false — отвязывает только админ"`
	Limit       *int       `json:"limit" doc:"Сколько отвязок за days суток; null — без предела"`
	Days        int        `json:"days"`
	Left        *int       `json:"left" doc:"Сколько отвязок осталось; null — без предела"`
	NextAt      *time.Time `json:"next_at" doc:"Когда откроется следующая; null — можно сейчас"`
	Returns     string     `json:"returns" enum:"at_once,later,by_admin" doc:"Вернётся ли отвязанное устройство само: at_once — сразу, later — через return_hours часов, by_admin — когда разрешит админ"`
	ReturnHours *int       `json:"return_hours" doc:"Есть у returns=later"`
}

// ReissueState is whether the subscriber may take a new link now.
type ReissueState struct {
	Enabled bool       `json:"enabled" doc:"false — перевыпускает только админ"`
	Limit   *int       `json:"limit" doc:"Сколько перевыпусков за days суток; null — без предела"`
	Days    int        `json:"days"`
	Left    *int       `json:"left" doc:"Сколько перевыпусков осталось; null — без предела"`
	NextAt  *time.Time `json:"next_at" doc:"Когда откроется следующий; null — можно сейчас"`
}

// GrantsLeft is what is left of the packages of subscription userID, ErrNotFound without one.
func (s *Service) GrantsLeft(ctx context.Context, userID int64) (GrantsLeft, error) {
	u, err := s.user(ctx, userID)
	if err != nil {
		return GrantsLeft{}, err
	}
	q, now := s.d.Store.Q, s.d.Now()
	grants, err := domain.UserGrantsLeft(ctx, q, userID, now)
	if err != nil {
		return GrantsLeft{}, err
	}
	pools, err := Pools(ctx, q, []db.User{u}, now)
	if err != nil {
		return GrantsLeft{}, err
	}
	return GrantsLeft{Main: grants.Main(userID),
		Pools: model.Each(orEmpty(pools[userID]), func(p AccountPool) PoolLeft { return PoolLeft{Name: p.Name, Left: p.Packages} })}, nil
}

// UnbindState is whether the subscriber of userID may unbind a device now, ErrNotFound without one.
func (s *Service) UnbindState(ctx context.Context, userID int64) (UnbindState, error) {
	if _, err := s.user(ctx, userID); err != nil {
		return UnbindState{}, err
	}
	st, err := s.d.Devices.UnbindState(ctx, userID)
	if err != nil {
		return UnbindState{}, err
	}
	out := UnbindState{Enabled: !st.Rules.Off, Days: st.Rules.Days, NextAt: timeOrNil(st.Next), Returns: returnsLater}
	out.Limit, out.Left = limitOf(st.Rules.Limit, st.Left())
	switch st.Rules.ReturnHours {
	case 0:
		out.Returns = returnsAtOnce
	case domain.ReturnNever:
		out.Returns = returnsByAdmin
	default:
		out.ReturnHours = &st.Rules.ReturnHours
	}
	return out, nil
}

// ReissueState is whether the subscriber of userID may take a new link now, ErrNotFound without one.
func (s *Service) ReissueState(ctx context.Context, userID int64) (ReissueState, error) {
	if _, err := s.user(ctx, userID); err != nil {
		return ReissueState{}, err
	}
	st, err := s.d.Users.ReissueState(ctx, userID)
	if err != nil {
		return ReissueState{}, err
	}
	out := ReissueState{Enabled: !st.Rules.Off, Days: st.Rules.Days, NextAt: timeOrNil(st.Next)}
	out.Limit, out.Left = limitOf(st.Rules.Limit, st.Left())
	return out, nil
}

// limitOf is a limit of the admin's rules with what is left of it, nil both without one (0).
func limitOf(limit, left int) (ofRules, stillLeft *int) {
	if limit == 0 {
		return nil, nil
	}
	return &limit, &left
}

// user is subscription id, whoever has it.
func (s *Service) user(ctx context.Context, id int64) (db.User, error) {
	return found(s.d.Store.Q.GetUser(ctx, id))
}

// Owned is subscription userID of the account tgID; ErrNotFound for another's and for one that is not
// there alike.
func (s *Service) Owned(ctx context.Context, tgID, userID int64) (db.User, error) {
	return found(s.d.Store.Q.GetAccountSubscription(ctx, db.GetAccountSubscriptionParams{TgID: tgID, UserID: userID}))
}

// found is a row read by its id, ErrNotFound for none.
func found(u db.User, err error) (db.User, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return db.User{}, ErrNotFound
	}
	return u, err
}
