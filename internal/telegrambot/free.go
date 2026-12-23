package telegrambot

import (
	"context"
	"fmt"

	"mikan/internal/tgapi"
)

const cmdFreePlan = "fp"

// freePlanScreen is "fp": it gives the free plan. An account that is not in the channel the plan asks
// for gets the channel's buttons, the check taking the plan again.
func freePlanScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	given, err := b.d.API.FreePlan(ctx, t.Acc)
	if err == nil {
		return t.given(t.W.FreeDone, given), nil
	}
	switch refusalReason(err) {
	case "free_channel":
		return Screen{HTML: safe(t.W.FreeChannel),
			Keyboard: &tgapi.Keyboard{InlineKeyboard: append(t.channelRows(cmdFreePlan), t.backRow(cmdMenu))}}, nil
	case "free_active":
		return t.said(t.W.FreeActive, cmdMenu), nil
	case "free_off":
		return t.said(t.W.FreeOff, cmdMenu), nil
	case "too_many_subs", "link_limit":
		return t.said(fmt.Sprintf(t.W.LinkLimit, t.Service.SubscriptionsMax), cmdMenu), nil
	}
	b.d.Log.Warn("the free plan is not given", "err", err)
	return t.said(t.W.FreeFail, cmdMenu), nil
}

// given says in done what a subscription for nothing has, with the button that opens it.
func (t *Turn) given(done string, what Given) Screen {
	return Screen{HTML: safe(fmt.Sprintf(done, what.Summary)),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{{Text: t.W.TrialOpen, CallbackData: cmdMenu}}}}}
}
