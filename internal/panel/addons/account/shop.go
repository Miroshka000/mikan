package account

import (
	"context"
)

// Shop is what the panel sells now, whoever buys.
type Shop struct {
	Selling          bool          `json:"selling" doc:"Продаёт ли панель сейчас: продажи включены и работает хотя бы один способ оплаты"`
	NewSubscriptions bool          `json:"new_subscriptions" doc:"Продаются ли новые подписки или только продление"`
	Methods          []PayMethod   `json:"methods" doc:"Способы оплаты, которые сейчас работают"`
	Trial            *ShopTrial    `json:"trial" required:"false" doc:"Пробный период; null — его нет"`
	FreePlan         *ShopFreePlan `json:"free_plan" required:"false" doc:"Бесплатный тариф; null — его нет"`
}

// ShopTrial is the trial.
type ShopTrial struct {
	TariffID int64 `json:"tariff_id"`
	Paid     bool  `json:"paid" doc:"Пробный период платный: его покупают счётом"`
}

// ShopFreePlan is the free plan.
type ShopFreePlan struct {
	TariffID     int64 `json:"tariff_id"`
	NeedsChannel bool  `json:"needs_channel" doc:"Нужна подписка на канал"`
}

// noAccount is an account that has nothing: what billing offers to it, it offers to anyone new.
const noAccount = 0

// Shop is the shop now.
func (s *Service) Shop(ctx context.Context) Shop {
	b := s.d.Billing
	cfg := b.Config(ctx)
	tills := s.tills(ctx, b.Available(ctx), s.d.Lang(ctx))
	out := Shop{Selling: len(tills) > 0, NewSubscriptions: cfg.AllowNew, Methods: make([]PayMethod, 0, len(tills))}
	for _, t := range tills {
		out.Methods = append(out.Methods, t.PayMethod)
	}
	paid := cfg.TrialPaid()
	if t, ok := b.TrialTariff(ctx); ok && (!paid || len(pricesOf(tills, cfg.TrialStars, cfg.TrialRub)) > 0) {
		out.Trial = &ShopTrial{TariffID: t.ID, Paid: paid}
	}
	if o, ok := b.FreeOffer(ctx, noAccount); ok {
		out.FreePlan = &ShopFreePlan{TariffID: o.Tariff.ID, NeedsChannel: o.Channel != ""}
	}
	return out
}
