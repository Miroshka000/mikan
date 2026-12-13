package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// ActiveBoostView describes a currently active speed boost on a user.
type ActiveBoostView struct {
	SpeedMbps      int64      `json:"speed_mbps" doc:"Скорость буста, Мбит/с (0 при unlimited=true)"`
	Unlimited      bool       `json:"unlimited" doc:"Без ограничения скорости на время буста"`
	ExpiresAt      *time.Time `json:"expires_at" doc:"Когда буст истечёт по времени; null — без лимита по времени"`
	VolumeBytes    *int64     `json:"volume_bytes" doc:"Исходный лимит объёма в байтах; null — без лимита по объёму"`
	RemainingBytes *int64     `json:"remaining_bytes" doc:"Оставшийся объём буста в байтах; null — без лимита по объёму"`
	ExcludeFUP     bool       `json:"exclude_fup" doc:"Не учитывать трафик буста в пороге FUP"`
	Source         string     `json:"source" enum:"tariff,manual" doc:"Источник буста: tariff — от тарифа, manual — выдан вручную"`
	CreatedAt      time.Time  `json:"created_at"`
}

// SpeedStateView reports the user's current effective speed and FUP/boost telemetry.
type SpeedStateView struct {
	EffectiveMbps *int64           `json:"effective_mbps" doc:"Действующая скорость сейчас, Мбит/с; null — без ограничения"`
	Mode          string           `json:"mode" enum:"normal,fup,boost" doc:"Текущий режим скорости: normal, fup или boost"`
	FUPWindowUsed int64            `json:"fup_window_used" doc:"Расход трафика за текущее окно FUP в байтах"`
	FUPWindowMin  int              `json:"fup_window_minutes" doc:"Окно оценки FUP в минутах (0 если FUP выключен)"`
	FUPTier       *int             `json:"fup_tier" doc:"Индекс активной ступени FUP (0..N-1); null — ступень не активна"`
	FUPTierSpeed  *int64           `json:"fup_tier_speed_mbps" doc:"Скорость активной ступени FUP, Мбит/с; null — ступень не активна"`
	Boost         *ActiveBoostView `json:"boost" doc:"Активный буст скорости; null — нет"`
}

type grantBoostInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		SpeedMbps       int64      `json:"speed_mbps,omitempty" minimum:"0" maximum:"100000" doc:"Скорость буста, Мбит/с (выше базовой полки; 0 при unlimited=true)"`
		Unlimited       bool       `json:"unlimited,omitempty" doc:"Без ограничения скорости на время буста"`
		DurationMinutes *int64     `json:"duration_minutes,omitempty" minimum:"1" maximum:"525600" doc:"Длительность буста в минутах (взаимоисключающе с expires_at)"`
		ExpiresAt       *time.Time `json:"expires_at,omitempty" doc:"Точное время окончания буста (взаимоисключающе с duration_minutes)"`
		VolumeBytes     *int64     `json:"volume_bytes,omitempty" minimum:"1" doc:"Лимит объёма буста в байтах"`
		ExcludeFUP      bool       `json:"exclude_fup,omitempty" doc:"Не учитывать трафик во время буста в скользящем окне FUP"`
	}
}

func (h *handlers) registerUserBoost(tags []string) {
	huma.Register(h.api, huma.Operation{
		OperationID: "grant-user-boost",
		Method:      http.MethodPost,
		Path:        "/api/v1/users/{id}/boost",
		Summary:     "Выдать буст скорости клиенту",
		Tags:        tags,
	}, h.grantUserBoost)
	huma.Register(h.api, huma.Operation{
		OperationID: "revoke-user-boost",
		Method:      http.MethodDelete,
		Path:        "/api/v1/users/{id}/boost",
		Summary:     "Досрочно снять активный буст скорости",
		Tags:        tags,
	}, h.revokeUserBoost)
}

func (h *handlers) grantUserBoost(ctx context.Context, in *grantBoostInput) (*userOutput, error) {
	b := in.Body
	grant, err := h.d.Users.GrantBoost(ctx, in.ID, domain.BoostGrantInput{
		SpeedMbps:       b.SpeedMbps,
		Unlimited:       b.Unlimited,
		DurationMinutes: b.DurationMinutes,
		ExpiresAt:       b.ExpiresAt,
		VolumeBytes:     b.VolumeBytes,
		ExcludeFUP:      b.ExcludeFUP,
	})
	if err != nil {
		return nil, mapDomainErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "user.boost_grant", "user", strconv.FormatInt(in.ID, 10), map[string]any{
		"speed_mbps": grant.SpeedMbps, "unlimited": grant.Unlimited,
		"expires_at": store.Int64Ptr(grant.ExpiresAt), "volume_bytes": store.Int64Ptr(grant.VolumeBytes),
		"exclude_fup": grant.ExcludeFup,
	})
	u, err := h.d.Users.Get(ctx, in.ID)
	return h.userResult(ctx, u, err)
}

func (h *handlers) revokeUserBoost(ctx context.Context, in *userIDInput) (*userOutput, error) {
	removed, err := h.d.Users.RevokeBoost(ctx, in.ID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if removed {
		h.audit(ctx, sessionOf(ctx).AdminID, "user.boost_revoke", "user", strconv.FormatInt(in.ID, 10), nil)
	}
	u, err := h.d.Users.Get(ctx, in.ID)
	return h.userResult(ctx, u, err)
}

func (h *handlers) viewSpeedState(u db.User, env userEnv, now time.Time) SpeedStateView {
	var tariffFUP *domain.FUPConfig
	if u.TariffID.Valid {
		tariffFUP = env.tariffFUP[u.TariffID.Int64]
	}
	var boostPtr *db.UserBoost
	if b, ok := env.boosts[u.ID]; ok {
		boostPtr = &b
	}
	st := h.d.Speed.ResolveSpeed(u, tariffFUP, boostPtr, now)
	out := SpeedStateView{
		Mode:          st.Mode,
		FUPWindowUsed: st.FUPWindowUsed,
		FUPWindowMin:  st.FUPWindowMin,
	}
	if st.EffectiveMbps > 0 {
		v := st.EffectiveMbps
		out.EffectiveMbps = &v
	}
	if st.FUPTier >= 0 {
		tier := st.FUPTier
		speed := st.FUPTierSpeed
		out.FUPTier = &tier
		out.FUPTierSpeed = &speed
	}
	if st.ActiveBoost != nil {
		b := st.ActiveBoost
		out.Boost = &ActiveBoostView{
			SpeedMbps:      b.SpeedMbps,
			Unlimited:      b.Unlimited,
			ExpiresAt:      store.TimePtr(b.ExpiresAt),
			VolumeBytes:    store.Int64Ptr(b.VolumeBytes),
			RemainingBytes: store.Int64Ptr(b.RemainingBytes),
			ExcludeFUP:     b.ExcludeFup,
			Source:         b.Source,
			CreatedAt:      store.Time(b.CreatedAt),
		}
	}
	return out
}
