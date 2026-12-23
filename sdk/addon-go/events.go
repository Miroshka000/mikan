package addon

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/events"
)

// The kinds of items the App has methods for.
const (
	kindEvent           = "event"
	kindNotice          = "bot.notice"
	kindGap             = "gap"
	kindPageCall        = "ui.rpc"
	kindConfigure       = "configure"
	kindCheck           = "check"
	kindSettingsChanged = "settings.changed"
	kindGrantChanged    = "grant.changed"
	kindMigrate         = "lifecycle.migrate"
	kindStop            = "stop"
)

// On takes the events of a type the manifest subscribes to. They come one by one, in the order of
// the feed, together with the notices and the gaps.
//
// A refusal of the panel that no repeat lifts, and Fail without retry, pass the event over. After
// any other error, or a panic, it comes again in a minute, ten times or an hour in all, and holds
// up those behind it meanwhile.
func On[T any](a *App, t events.Type[T], h func(*Ctx, events.Event[T]) error) {
	if a.events[t.Name()] != nil {
		a.fault("%s has two handlers", t.Name())
	}
	a.events[t.Name()] = func(c *Ctx, it *Item) (any, error) {
		var e events.Event[T]
		if err := decode(it.Body, &e); err != nil {
			return nil, err
		}
		return nil, h(c, e)
	}
}

// eventOf hands an event to the handler of its type. One without a handler is passed over.
func eventOf(handlers map[string]handler) handler {
	return func(c *Ctx, it *Item) (any, error) {
		var e struct {
			Type string `json:"type"`
		}
		if err := decode(it.Body, &e); err != nil {
			return nil, err
		}
		if h := handlers[e.Type]; h != nil {
			return h(c, it)
		}
		return nil, nil
	}
}

// Notice takes the notices for subscribers, which the holder of the bot writes out and sends. They
// come as the events do.
func (a *App) Notice(h func(*Ctx, *bot.Notice) error) {
	a.Handle(kindNotice, func(c *Ctx, it *Item) (any, error) {
		var n bot.Notice
		if err := decode(it.Body, &n); err != nil {
			return nil, err
		}
		if n.Interaction != nil && n.Account != nil {
			c.Subject = &Subject{Account: *n.Account}
		}
		return nil, h(c, &n)
	})
}

// Gap tells that the addon was away for longer than the feed keeps the events, a week: those
// between are gone, and lists catch up with what they said.
func (a *App) Gap(h func(*Ctx, events.Gap) error) {
	a.Handle(kindGap, func(c *Ctx, it *Item) (any, error) {
		var g events.Gap
		if err := decode(it.Body, &g); err != nil {
			return nil, err
		}
		return nil, h(c, g)
	})
}

// decode reads the body of an item. One that is not of its kind would come the same again. The
// error does not quote it: the bodies are about people.
func decode(body []byte, out any) error {
	err := json.Unmarshal(body, out)
	var field *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &field):
		err = fmt.Errorf("the field %q of the item is of another type", field.Field)
	default:
		err = errors.New("the item is not of its kind")
	}
	return Fail("bad_item", false, err)
}
