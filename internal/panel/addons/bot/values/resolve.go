package values

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subqr"
)

// Subscriptions reads whose the subscriptions are (db.Queries).
type Subscriptions interface {
	ListPlaceholderSubscriptions(ctx context.Context, tgID int64) ([]db.ListPlaceholderSubscriptionsRow, error)
}

// Links makes the links of subscriptions that take more than the address (subsrc.Handler).
type Links interface {
	// HappLinks are the links that open Happ with the subscriptions of tokens, by token.
	HappLinks(ctx context.Context, tokens []string) (map[string]string, error)
	// ImportAddress is the page that opens app with the subscription of token, whose group is
	// group; "" when there is no such page, and apps are then those that have one.
	ImportAddress(ctx context.Context, token string, group int64, app string) (address string, apps []string, err error)
}

// Resolver reads the values of placeholders.
type Resolver struct {
	Subscriptions Subscriptions
	Links         Links
	// SubBase is the address of the subscriptions with its secret path, "" when there is none.
	SubBase func(ctx context.Context) string
	// MiniApp is the address of the Mini App, "" when it is off or Telegram would not load it.
	MiniApp func(ctx context.Context) string
}

// Chat is where a message goes. The zero one is no chat: the menu button of them all, which
// takes nothing of a subscriber's.
type Chat struct {
	Kind rules.Chat
	ID   int64
}

// Values are the values of the placeholders of one message, for the one who gets it.
type Values map[Placeholder]string

// Known is a value an addon must not see and what it reads instead.
type Known struct{ Value, Placeholder string }

// Known are the values that went out with the message, each once and the longest first, for one
// may begin with another. That of a QR code is not among them: it went as a picture.
func (v Values) Known() []Known {
	var out []Known
	for p, value := range v {
		if p.Name != subQR {
			out = append(out, Known{Value: value, Placeholder: p.String()})
		}
	}
	slices.SortFunc(out, func(a, b Known) int {
		return cmp.Or(cmp.Compare(len(b.Value), len(a.Value)), strings.Compare(a.Value, b.Value), strings.Compare(a.Placeholder, b.Placeholder))
	})
	return slices.CompactFunc(out, func(a, b Known) bool { return a.Value == b.Value })
}

// QR draws the picture a sub_qr stands for.
func (v Values) QR(p Placeholder) ([]byte, error) {
	value, ok := v[p]
	if !ok || p.Name != subQR {
		return nil, fmt.Errorf("values: %s is no QR code that was resolved", p)
	}
	return subqr.PNG(value)
}

// Resolve reads the values of all the placeholders of a message to chat, its texts and its
// fields together: whose the subscriptions are is asked once, by the chat and not by what the
// addon says. It may go to the network (Links.HappLinks), so it is not for a transaction.
func (r *Resolver) Resolve(ctx context.Context, chat Chat, list []Placeholder) (Values, error) {
	var ofSubscriber []Placeholder
	out := Values{}
	for _, p := range list {
		if _, done := out[p]; done {
			continue
		}
		out[p] = ""
		if p.Name == miniApp {
			var err error
			if out[p], err = r.miniApp(ctx, chat, p); err != nil {
				return nil, err
			}
			continue
		}
		if chat.Kind != rules.Contacts {
			return nil, denied(p.String(), whyChat)
		}
		ofSubscriber = append(ofSubscriber, p)
	}
	if len(ofSubscriber) == 0 {
		return out, nil
	}
	if err := r.subscriber(ctx, chat.ID, ofSubscriber, out); err != nil {
		return nil, err
	}
	return out, nil
}

// miniApp is the address of the Mini App for the button that opens it. Telegram has no such
// buttons in groups.
func (r *Resolver) miniApp(ctx context.Context, chat Chat, p Placeholder) (string, error) {
	if chat.Kind == rules.Granted {
		return "", denied(p.String(), whyChat)
	}
	address := r.MiniApp(ctx)
	if address == "" {
		return "", denied(p.String(), whyMiniApp)
	}
	if p.Anchor != "" {
		address += "#" + p.Anchor
	}
	return address, nil
}

// subscriber writes to out the values of list, placeholders of subscriptions, for Telegram
// account tgID. All of them are its own before the value of any is made.
func (r *Resolver) subscriber(ctx context.Context, tgID int64, list []Placeholder, out Values) error {
	own, err := r.Subscriptions.ListPlaceholderSubscriptions(ctx, tgID)
	if err != nil {
		return err
	}
	base := r.SubBase(ctx)
	of := make([]db.ListPlaceholderSubscriptionsRow, len(list))
	var happ []string
	for i, p := range list {
		n := slices.IndexFunc(own, func(s db.ListPlaceholderSubscriptionsRow) bool { return p.User == 0 || s.ID == p.User })
		if n < 0 || base == "" {
			return denied(p.String(), whyOwner)
		}
		if of[i] = own[n]; p.Name == happLink {
			happ = append(happ, own[n].SubToken)
		}
	}
	var happLinks map[string]string
	if len(happ) > 0 {
		if happLinks, err = r.Links.HappLinks(ctx, happ); err != nil {
			return err
		}
	}
	for i, p := range list {
		var value string
		switch p.Name {
		case subLink, subQR:
			value = base + "/" + of[i].SubToken
		case happLink:
			value = happLinks[of[i].SubToken]
		case appLink:
			if value, err = r.appLink(ctx, of[i], p); err != nil {
				return err
			}
		}
		if value == "" {
			return fmt.Errorf("values: %s has no value", p)
		}
		out[p] = value
	}
	return nil
}

// appLink is the address that adds subscription s to the app p names.
func (r *Resolver) appLink(ctx context.Context, s db.ListPlaceholderSubscriptionsRow, p Placeholder) (string, error) {
	address, apps, err := r.Links.ImportAddress(ctx, s.SubToken, s.GroupID, p.Arg)
	if err != nil {
		return "", err
	}
	if address == "" {
		return "", noSuchApp(p, apps)
	}
	return address, nil
}
