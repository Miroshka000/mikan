package telegrambot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

const (
	// modeOnline: the limit counts the devices connected at once, none of them holds a place.
	modeOnline = "online"

	// Whether an unbound device comes back by itself (api.UnbindState.Returns).
	returnsLater   = "later" // after ReturnHours
	returnsByAdmin = "by_admin"
)

// devicesScreen is "d": the devices of the subscription.
func devicesScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	if !t.Service.DeviceBinding {
		return t.devicesOff(), nil
	}
	return b.deviceList(t, b.unbindState(ctx, t.Current().User)), nil
}

// confirmUnbindScreen is "dc:<device>": whether to unbind it. The list stands in for the question
// when the device is gone or none may be unbound now.
func confirmUnbindScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	if !t.Service.DeviceBinding {
		return t.devicesOff(), nil
	}
	s := t.Current()
	state := b.unbindState(ctx, s.User)
	d := deviceOf(s, arg)
	if d == nil || !mayUnbind(state) {
		return b.deviceList(t, state), nil
	}
	return t.confirmUnbind(d, state), nil
}

// unbindDevice is "du:<device>".
func unbindDevice(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error) {
	s := t.Current()
	if s == nil {
		return cmdMenu, "", nil
	}
	d := deviceOf(s, arg)
	if d == nil {
		return "d", "", nil
	}
	err = b.d.API.Unbind(ctx, t.Acc, s.User, d.ID)
	switch reason := refusedFor(err); {
	case err == nil:
		return "d", fmt.Sprintf(t.W.Unbound, t.deviceName(d)), nil
	case goneFor(err):
		return "d", "", nil
	case reason == refusedUnbindOff:
		return "d", t.W.UnbindOff, nil
	case reason == refusedUnbindCooldown:
		if state := b.unbindState(ctx, s.User); state.NextAt != nil {
			return "d", t.unbindWait(*state.NextAt), nil
		}
		return "d", "", nil // the next one may be unbound already: the list says how many
	}
	return "d", t.W.UnbindFailed, err
}

// unbindState is what the subscriber may unbind. When the panel does not say, the buttons stay: it
// refuses by itself.
func (b *Bot) unbindState(ctx context.Context, user int64) api.UnbindState {
	state, err := b.d.API.UnbindState(ctx, user)
	if err != nil {
		b.d.Log.Warn("the rules of unbinding", "err", err)
		return api.UnbindState{Enabled: true}
	}
	return state
}

func mayUnbind(state api.UnbindState) bool { return state.Enabled && state.NextAt == nil }

func (t *Turn) unbindWait(next time.Time) string {
	return fmt.Sprintf(t.W.Wait, t.W.When(next.UTC()))
}

// deviceOf is the device a button names by its id, nil for one the subscription has not.
func deviceOf(s *api.AccountSubscription, arg string) *api.AccountDevice {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return nil
	}
	for i := range s.Devices {
		if s.Devices[i].ID == id {
			return &s.Devices[i]
		}
	}
	return nil
}

func (t *Turn) devicesHead() string {
	return "<b>" + safe(t.W.DevicesTitle) + "</b> · " + safe(t.Current().Vars["devices"])
}

// devicesOff is the screen while the panel binds no devices: the limit is of addresses then.
func (t *Turn) devicesOff() Screen {
	limit := "∞"
	if n := t.Current().DeviceLimit; n != nil {
		limit = strconv.FormatInt(*n, 10)
	}
	return Screen{HTML: t.WithNotice(t.devicesHead() + "\n\n" + safe(fmt.Sprintf(t.W.DevicesOff, limit))),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{t.backRow(cmdMenu)}}}
}

// deviceList has a button to unbind each device while one may be unbound.
func (b *Bot) deviceList(t *Turn, state api.UnbindState) Screen {
	s, now := t.Current(), b.d.Now()
	lines := []string{t.devicesHead(), ""}
	if t.Notice == "" && state.NextAt != nil && len(s.Devices) > 0 {
		// No buttons to tap while the limit is reached: the line says when they come back.
		lines = append([]string{"<b>" + safe(t.unbindWait(*state.NextAt)) + "</b>", ""}, lines...)
	}
	if len(s.Devices) == 0 {
		lines = append(lines, safe(t.W.DevicesNone))
	}
	var rows [][]tgapi.Button
	for i := range s.Devices {
		d := &s.Devices[i]
		name := t.deviceName(d)
		lines = append(lines, fmt.Sprintf("%d. %s — %s", i+1, safe(name), safe(t.deviceDetails(d, now))))
		if mayUnbind(state) {
			rows = append(rows, []tgapi.Button{{Text: "❌ " + plain(name), CallbackData: "dc:" + strconv.FormatInt(d.ID, 10)}})
		}
	}
	if len(s.Devices) > 0 {
		lines = append(lines, "", safe(t.devicesNote(s, state)))
	}
	return Screen{HTML: t.WithNotice(strings.Join(lines, "\n")), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow(cmdMenu))}}
}

// confirmUnbind asks whether to unbind d, and says when it may come back. That is not known of the
// place the apps without an id share: the panel does not tell them apart.
func (t *Turn) confirmUnbind(d *api.AccountDevice, state api.UnbindState) Screen {
	text := fmt.Sprintf(t.W.ConfirmUnbind, t.deviceName(d))
	if !d.Shared {
		switch hours := returnHours(state); {
		case state.Returns == returnsByAdmin:
			text += "\n\n" + t.W.ConfirmNever
		case hours > 0:
			text += "\n\n" + fmt.Sprintf(t.W.ConfirmReturn, t.W.Span(hours))
		}
	}
	return Screen{HTML: t.WithNotice(safe(text)), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{{
		{Text: t.W.YesUnbind, CallbackData: "du:" + strconv.FormatInt(d.ID, 10)}, {Text: t.W.Cancel, CallbackData: "d"}}}}}
}

// returnHours is how long an unbound device stays away, 0 when it may come back at once.
func returnHours(state api.UnbindState) int {
	if state.Returns != returnsLater || state.ReturnHours == nil {
		return 0
	}
	return int(*state.ReturnHours)
}

// deviceName is the device's own name, else what its app reported.
func (t *Turn) deviceName(d *api.AccountDevice) string {
	switch {
	case told(d.Name) != "":
		return *d.Name
	case d.Shared:
		return t.W.SharedPlace
	case told(d.Model) != "":
		return *d.Model
	case told(d.Os) != "":
		return systemOf(d)
	}
	return t.W.Device
}

// deviceDetails is what the list says of a device after its name: its model and system, the app,
// the traffic used and when it was seen.
func (t *Turn) deviceDetails(d *api.AccountDevice, now time.Time) string {
	var details []string
	if told(d.Name) != "" && told(d.Model) != "" {
		details = append(details, *d.Model)
	}
	if !d.Shared && told(d.Model) != "" && told(d.Os) != "" {
		details = append(details, systemOf(d))
	}
	if app, _, _ := strings.Cut(strings.TrimSpace(told(d.App)), " "); app != "" {
		details = append(details, strings.Replace(app, "/", " ", 1))
	}
	if d.Traffic > 0 {
		details = append(details, t.W.Bytes(d.Traffic))
	}
	return strings.Join(append(details, t.W.Ago(d.LastSeenAt, now)), " · ")
}

func systemOf(d *api.AccountDevice) string {
	return strings.TrimSpace(told(d.Os) + " " + told(d.OsVersion))
}

// told is a field the panel leaves out for a grant without the subscribers' data.
func told(field *string) string {
	if field == nil {
		return ""
	}
	return *field
}

// devicesNote is what stands under the list: what an unbind does and what is left of them.
func (t *Turn) devicesNote(s *api.AccountSubscription, state api.UnbindState) string {
	w := t.W
	note := []string{w.DevicesNote}
	if state.Left != nil && state.Limit != nil && mayUnbind(state) {
		note = append(note, fmt.Sprintf(w.UnbindLeft, *state.Left, *state.Limit, w.Period(int(state.Days))))
	}
	if s.DeviceMode == modeOnline {
		note = append(note, w.OnlineNote)
	}
	switch hours := returnHours(state); {
	case !state.Enabled:
		note = append(note, w.UnbindOff)
	case state.Returns == returnsByAdmin:
		note = append(note, w.ReturnNever)
	case hours > 0:
		note = append(note, fmt.Sprintf(w.ReturnNote, w.Span(hours)))
	}
	return strings.Join(note, " ")
}
