package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The adapters of protocol v1, which the marketplace (addons.Manager) installs and runs: their
// settings, kept by the panel and sent with every call, and the calls themselves. Billing asks
// addons.Manager nowhere else.

// AddonConfig is what the admin set for an adapter: on or off, and its settings (secrets
// included; the API never sends those back).
type AddonConfig struct {
	Enabled bool            `json:"enabled"`
	Values  addons.Settings `json:"values"`
}

// AddonSettingError: a setting does not fit the adapter's description of it, or the
// adapter takes no rubles (Key "currency").
type AddonSettingError struct{ Key string }

func (e *AddonSettingError) Error() string { return "addon_setting: " + e.Key }

// ErrAddonMoved: protocol v3 has the adapter, and its settings with it.
var ErrAddonMoved = errors.New("addon_moved")

func addonKey(id string) string { return "addon." + id }

func (s *Service) AddonConfig(ctx context.Context, id string) (AddonConfig, error) {
	c, _, err := settings.Get[AddonConfig](ctx, s.d.Settings, addonKey(id))
	if c.Values == nil {
		c.Values = addons.Settings{}
	}
	return c, err
}

// SetAddonConfig checks the settings against the adapter's own description and, to switch it
// on, that they are complete and the provider takes them; then keeps them. A secret left empty
// keeps the saved one, as the built-in providers do.
func (s *Service) SetAddonConfig(ctx context.Context, id string, enabled bool, values addons.Settings) (AddonConfig, error) {
	if s.d.Addons == nil {
		return AddonConfig{}, addons.ErrUnavailable
	}
	info, err := s.d.Addons.Info(ctx, id)
	if err != nil {
		return AddonConfig{}, err
	}
	old, err := s.AddonConfig(ctx, id)
	if err != nil {
		return AddonConfig{}, err
	}
	next := AddonConfig{Enabled: enabled}
	if next.Values, err = mergedSettings(old.Values, info, values); err != nil {
		return AddonConfig{}, err
	}
	if enabled {
		// Switched off, the settings may wait half filled in.
		if err := s.checkAddonSettings(ctx, id, info, next.Values); err != nil {
			return AddonConfig{}, err
		}
	}
	return next, s.saveAddonConfig(ctx, id, next)
}

// saveAddonConfig keeps c for the adapter id unless protocol v3 has it by now: the move sealed the provider's
// keys, and here they would lie in the open again. It is asked in the transaction that writes, as the move
// may come while the provider looks at the settings.
func (s *Service) saveAddonConfig(ctx context.Context, id string, c AddonConfig) error {
	return s.d.Store.Tx(ctx, func(q *db.Queries) error {
		moved, err := q.AddonIIDInstalled(ctx, id)
		if err != nil {
			return fmt.Errorf("the protocol of the payment adapter %s: %w", id, err)
		}
		if moved {
			return ErrAddonMoved
		}
		return settings.Set(ctx, settings.New(q), addonKey(id), c)
	})
}

// mergedSettings are the settings to keep: the values given, each checked by the adapter's
// description. One left out, and a secret left empty, stays as it was (old).
func mergedSettings(old addons.Settings, info addons.Info, values addons.Settings) (addons.Settings, error) {
	next := addons.Settings{}
	for _, f := range info.Settings {
		v, given := values[f.Key]
		if !addons.KnownField(f.Type) {
			// A type this panel cannot check is not saved. It is refused only if the
			// request sets it, so the rest of the form still saves; switching on still
			// needs it when it is required.
			if v != nil {
				return nil, &AddonSettingError{Key: f.Key}
			}
			continue
		}
		if !given || f.Secret && v == "" {
			v = old[f.Key]
		}
		v, ok := fieldValue(f, v)
		if !ok {
			return nil, &AddonSettingError{Key: f.Key}
		}
		if v != nil {
			next[f.Key] = v
		}
	}
	return next, nil
}

// checkAddonSettings says why the adapter cannot be switched on with values: one it requires is
// missing, it takes no rubles, or its provider refuses them.
func (s *Service) checkAddonSettings(ctx context.Context, id string, info addons.Info, values addons.Settings) error {
	if key, missing := missingSetting(info, values); missing {
		return &AddonSettingError{Key: key}
	}
	if !info.Takes("RUB") {
		return &AddonSettingError{Key: "currency"}
	}
	c, err := s.d.Addons.Client(id)
	if err != nil {
		return err
	}
	return c.Check(ctx, values)
}

// missingSetting is the first setting the adapter requires that values leave out.
func missingSetting(info addons.Info, values addons.Settings) (key string, missing bool) {
	for _, f := range info.Settings {
		if f.Required && values[f.Key] == nil {
			return f.Key, true
		}
	}
	return "", false
}

// fieldValue checks one setting by the adapter's description; nil is "not set". A type the
// panel does not know never passes: it could not say what the value may be.
func fieldValue(f addons.Field, v any) (any, bool) {
	switch f.Type {
	case addons.FieldBool:
		if _, ok := v.(bool); v != nil && !ok {
			return nil, false
		}
		return v, true
	case addons.FieldSelect:
		return selectValue(f, v)
	case addons.FieldNumber:
		return numberValue(f, v)
	case addons.FieldString, addons.FieldText:
		return textValue(f, v)
	case addons.FieldCode:
		return codeValue(v)
	}
	return nil, false
}

// stringIn is the text of a setting, "" for one that is not set; ok is false for another type.
func stringIn(v any) (str string, ok bool) {
	str, ok = v.(string)
	return str, ok || v == nil
}

func selectValue(f addons.Field, v any) (any, bool) {
	str, ok := stringIn(v)
	switch {
	case !ok:
		return nil, false
	case str == "":
		return nil, true
	case !slices.ContainsFunc(f.Options, func(o addons.Option) bool { return o.Value == str }):
		return nil, false
	}
	return str, true
}

// maxAddonText is the longest value of a string or text setting, in characters.
const maxAddonText = 4096

func textValue(f addons.Field, v any) (any, bool) {
	str, ok := stringIn(v)
	str = strings.TrimSpace(str)
	switch {
	case !ok:
		return nil, false
	case str == "":
		return nil, true
	case utf8.RuneCountInString(str) > maxAddonText:
		return nil, false
	case f.Type == addons.FieldString && f.Pattern != "":
		re, err := regexp.Compile(f.Pattern)
		if err != nil || !re.MatchString(str) {
			return nil, false
		}
	}
	return str, true
}

// codeValue does not trim: the indentation of a script is part of it.
func codeValue(v any) (any, bool) {
	str, ok := stringIn(v)
	switch {
	case !ok:
		return nil, false
	case strings.TrimSpace(str) == "":
		return nil, true
	case len(str) > addons.MaxCode, !utf8.ValidString(str):
		return nil, false
	}
	return str, true
}

// numberValue reads an integer setting: a JSON number without a fraction (or an empty
// string for "not set"), within the field's Min and Max. Stored as int64.
func numberValue(f addons.Field, v any) (any, bool) {
	var n int64
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		if x == "" {
			return nil, true
		}
		return nil, false
	case float64:
		// 2^53 is where a float stops holding every integer.
		if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
			return nil, false
		}
		n = int64(x)
	case int:
		n = int64(x)
	case int64:
		n = x
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			return nil, false
		}
		n = i
	default:
		return nil, false
	}
	if f.Min != nil && n < *f.Min || f.Max != nil && n > *f.Max {
		return nil, false
	}
	return n, true
}

// readyV1 are the adapters of protocol v1 that take rubles now: installed and running, switched
// on, with their required settings. Their descriptions are cached, so this asks nothing.
func (s *Service) readyV1(ctx context.Context) map[string]adapterInfo {
	if s.d.Addons == nil {
		return nil
	}
	st, err := s.d.Addons.State()
	if err != nil {
		return nil
	}
	ready := map[string]adapterInfo{}
	for id, a := range st.Of(addons.KindPayment) {
		if a.Status != "running" {
			continue
		}
		c, err := s.AddonConfig(ctx, id)
		if err != nil || !c.Enabled {
			continue
		}
		info, err := s.d.Addons.Info(ctx, id)
		if err != nil || !info.Takes("RUB") {
			continue
		}
		if _, missing := missingSetting(info, c.Values); !missing {
			ready[id] = infoV1(info)
		}
	}
	return ready
}

// adapterV1 is an adapter the marketplace runs, asked over its HTTP protocol.
type adapterV1 struct {
	s  *Service
	id string
}

func (a adapterV1) info(ctx context.Context) (adapterInfo, error) {
	info, err := a.s.d.Addons.Info(ctx, a.id)
	return infoV1(info), failureV1(err)
}

func infoV1(i addons.Info) adapterInfo {
	return adapterInfo{name: i.Name.In, capabilities: i.Capabilities}
}

func (a adapterV1) invoice(ctx context.Context, o adapterOrder) (adapterInvoice, error) {
	cl, values, err := a.client(ctx)
	if err != nil {
		return adapterInvoice{}, err
	}
	inv, err := cl.CreateInvoice(ctx, addons.InvoiceRequest{Settings: values, PaymentID: o.PaymentID, IdempotencyKey: o.Key,
		Amount: o.Amount, Currency: o.Currency, Description: o.Description, ReturnURL: o.ReturnURL, ReceiptEmail: o.ReceiptEmail,
		BrowserCheckout: o.BrowserCheckout, TgID: o.TgID, WebhookURL: o.WebhookURL})
	return adapterInvoice(inv), failureV1(err)
}

func (a adapterV1) status(ctx context.Context, externalID string) (adapterStatus, error) {
	cl, values, err := a.client(ctx)
	if err != nil {
		return adapterStatus{}, err
	}
	st, err := cl.Status(ctx, values, externalID)
	return adapterStatus(st), failureV1(err)
}

func (a adapterV1) webhook(ctx context.Context, n adapterNotice) (string, error) {
	cl, values, err := a.client(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errAddonOff, err)
	}
	ext, err := cl.Webhook(ctx, values, n.RemoteIP, n.Header, n.Body)
	return ext, failureV1(err)
}

func (a adapterV1) refund(ctx context.Context, r adapterRefund) error {
	cl, values, err := a.client(ctx)
	if err != nil {
		return err
	}
	return failureV1(cl.Refund(ctx, values, r.ExternalID, r.Amount, r.Key))
}

// client is the running adapter and its settings as they are saved now, which go with every call.
func (a adapterV1) client(ctx context.Context) (*addons.Client, addons.Settings, error) {
	c, err := a.s.AddonConfig(ctx, a.id)
	if err != nil {
		return nil, nil, err
	}
	cl, err := a.s.d.Addons.Client(a.id)
	return cl, c.Values, failureV1(err)
}

// failureV1 is err of the marketplace as billing reads it. The adapter's own code says why; a
// status under 500 is its refusal. One that is not running or does not answer may come back.
// What is left (an answer that is no JSON, a state file that is broken) stays as it is.
func failureV1(err error) error {
	var refused *addons.Error
	switch {
	case errors.As(err, &refused):
		return &adapterError{Code: refused.Code, Retry: refused.Status >= http.StatusInternalServerError, Err: err}
	case errors.Is(err, addons.ErrUnreachable), errors.Is(err, addons.ErrNotInstalled):
		return &adapterError{Code: "addon_unreachable", Retry: true, Err: err}
	}
	return err
}
