package account

import (
	"context"
	"strings"

	"mikan/internal/panel/action"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// viaAddon is where a subscriber asked for a new link from, as the journal has it.
const viaAddon = "addon"

// SetMenu keeps msgID, a message of the bot in the chat of tgID, as its menu. Whose message it is the
// caller has checked.
func (s *Service) SetMenu(ctx context.Context, tgID, msgID int64) error {
	return s.d.Store.Q.SetAccountMenu(ctx, db.SetAccountMenuParams{MenuMsgID: msgID, TgID: tgID, Now: s.d.Now().Unix()})
}

// SetCurrent makes subscription userID of the account tgID the one its bot shows.
func (s *Service) SetCurrent(ctx context.Context, tgID, userID int64) error {
	if _, err := s.Owned(ctx, tgID, userID); err != nil {
		return err
	}
	return s.d.Store.Q.SetAccountCurrent(ctx, db.SetAccountCurrentParams{Current: userID, TgID: tgID, Now: s.d.Now().Unix()})
}

// TagCampaign makes the account tgID that of the campaign of start, the parameter of its /start link
// (domain.CampaignPrefix with the code). false: it is not tagged, as it has a campaign or a
// subscription already, or the campaign is none.
func (s *Service) TagCampaign(ctx context.Context, tgID int64, start string) (bool, error) {
	code, marked := strings.CutPrefix(start, domain.CampaignPrefix)
	if !marked {
		return false, nil
	}
	return domain.NewCampaigns(s.d.Store, s.d.Now).Tag(asSubscriber(ctx), tgID, code)
}

// Reissue gives subscription userID of the account tgID a new link within the admin's rules for
// subscribers. Sending the link is the caller's, once this is done.
func (s *Service) Reissue(ctx context.Context, tgID, userID int64) error {
	if _, err := s.Owned(ctx, tgID, userID); err != nil {
		return err
	}
	_, err := s.d.Users.ReissueByOwner(asSubscriber(ctx), userID, viaAddon)
	return err
}

// Unbind frees the place of device deviceID of subscription userID of the account tgID, within the
// admin's rules for subscribers.
func (s *Service) Unbind(ctx context.Context, tgID, userID, deviceID int64) error {
	if _, err := s.Owned(ctx, tgID, userID); err != nil {
		return err
	}
	return s.d.Devices.Unbind(asSubscriber(ctx), userID, deviceID, true)
}

// asSubscriber is ctx of an action the subscriber asked an addon for: the events tell it as the
// subscriber's own, and the journal keeps the installation it came through.
func asSubscriber(ctx context.Context) context.Context { return action.As(ctx, action.Subscriber) }
