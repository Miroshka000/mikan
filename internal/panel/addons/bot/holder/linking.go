package holder

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tglink"
	"mikan/internal/tgapi"
)

const (
	// bareStart is what is left of a message that was a code or addresses alone.
	bareStart = "/start"
	// maxAddresses: how many addresses of one message are looked at, so that a long list is not a
	// hundred database lookups.
	maxAddresses = 3
)

var (
	// startWith is /start with what follows it.
	startWith = regexp.MustCompile(`^/start(?:@[A-Za-z0-9_]+)?\s+(.+)$`)
	// linkCode has the form of a code of tgate.LinkCode.
	linkCode = regexp.MustCompile(`^[A-Za-z0-9_-]{38}$`)
	// addressInText is an address as people send it: one of Telegram's may come without a scheme.
	addressInText = regexp.MustCompile(`(?i)https?://\S+|\b(?:t|telegram)\.me/\S+`)
	telegramHosts = []string{"t.me", "telegram.me"}
)

// afterAddress is the punctuation of the sentence an address stands in.
const afterAddress = ".,;:!?)]}>\"'»"

// Owners asks the owner of a subscription whether another account may have it.
type Owners interface {
	// Ask gives Asked, Busy or Declined. An update that comes again asks again.
	Ask(ctx context.Context, userID, owner, to int64) (LinkResult, error)
}

// LinkingDeps are what a Linking asks. All but Owners are required.
type LinkingDeps struct {
	Q        *db.Queries
	Settings *settings.Settings
	Links    *tglink.Service
	// UserOfCode is the subscription a code was made for (tgate.Gateway.UserOfCode).
	UserOfCode func(ctx context.Context, code string) (int64, error)
	// Owners is nil while the panel asks nobody: a subscription another account holds is Busy then.
	Owners Owners
	Now    func() time.Time
}

// Linking is the panel's Linker: it links the subscription whose code or address a subscriber sent.
// No error of its names the code or the address.
type Linking struct{ d LinkingDeps }

var _ Linker = (*Linking)(nil)

// NewLinking makes a Linking.
func NewLinking(d LinkingDeps) *Linking { return &Linking{d: d} }

// Intercept implements Linker. A message of a code or of addresses alone becomes a bare /start; in
// one with words the holder's Redactor puts a placeholder for the address.
func (l *Linking) Intercept(ctx context.Context, up tgapi.Update) (tgapi.Update, *Link, error) {
	text, tgID := strings.TrimSpace(up.Message.Text), up.Message.Chat.ID
	if m := startWith.FindStringSubmatch(text); m != nil {
		if !linkCode.MatchString(m[1]) {
			return up, nil, nil // the holder's own link
		}
		link, err := l.byCode(ctx, tgID, m[1])
		return started(up, link, err)
	}
	found := addressInText.FindAllString(text, maxAddresses)
	if len(found) == 0 {
		return up, nil, nil
	}
	link, err := l.byAddress(ctx, tgID, found)
	if err != nil || link == nil || hasWords(addressInText.ReplaceAllString(text, "")) {
		return up, link, err
	}
	return started(up, link, nil)
}

// byAddress acts on the first of the addresses that leads to a subscription, or is the bot's with a
// code. nil: none is the panel's; Invalid: one is, and leads nowhere.
func (l *Linking) byAddress(ctx context.Context, tgID int64, found []string) (*Link, error) {
	var dead bool
	for _, raw := range found {
		u := addressOf(raw)
		if u == nil {
			continue
		}
		link, err := l.byOne(ctx, tgID, u)
		if err != nil || link != nil {
			return link, err
		}
		if !dead && !ofTelegram(u) {
			if dead, err = l.ours(ctx, u); err != nil {
				return nil, err
			}
		}
	}
	if dead {
		return &Link{Result: Invalid}, nil
	}
	return nil, nil
}

// byOne acts on one address: the bot's with a code, or one that leads to a subscription. nil: neither.
func (l *Linking) byOne(ctx context.Context, tgID int64, u *url.URL) (*Link, error) {
	if ofTelegram(u) {
		code, err := l.codeIn(ctx, u)
		if err != nil || code == "" {
			return nil, err
		}
		return l.byCode(ctx, tgID, code)
	}
	user, ok, err := l.d.Links.UserOfAddress(ctx, u.Path)
	if err != nil || !ok {
		return nil, err
	}
	return l.link(ctx, tgID, user, events.LinkedByLink)
}

func ofTelegram(u *url.URL) bool {
	return slices.Contains(telegramHosts, strings.ToLower(u.Hostname()))
}

// addressOf reads an address of a text; nil: it is none.
func addressOf(raw string) *url.URL {
	raw = strings.TrimRight(raw, afterAddress)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// codeIn is what starts the panel's bot in an address of Telegram's when it has the form of a code;
// "": the address is another's, or the holder's own.
func (l *Linking) codeIn(ctx context.Context, u *url.URL) (string, error) {
	code := u.Query().Get("start")
	if !linkCode.MatchString(code) {
		return "", nil
	}
	bot, _, err := settings.Get[tgapi.User](ctx, l.d.Settings, tgate.KeyBot)
	if err != nil {
		return "", fmt.Errorf("holder: the service's bot: %w", err)
	}
	if bot.Username == "" || !strings.EqualFold(strings.Trim(u.Path, "/"), bot.Username) {
		return "", nil
	}
	return code, nil
}

// ours: u is where the panel serves subscriptions, whatever its token.
func (l *Linking) ours(ctx context.Context, u *url.URL) (bool, error) {
	paths, err := l.d.Settings.Paths(ctx)
	if err != nil {
		return false, fmt.Errorf("holder: the paths of subscriptions: %w", err)
	}
	if !slices.ContainsFunc([]string{paths.Sub, paths.Legacy}, func(p string) bool { return p != "" && strings.HasPrefix(u.Path, "/"+p+"/") }) {
		return false, nil
	}
	for _, read := range []func(context.Context) (settings.Endpoint, error){l.d.Settings.SubEndpoint, l.d.Settings.Endpoint} {
		at, err := read(ctx)
		if err != nil {
			return false, fmt.Errorf("holder: the panel's address: %w", err)
		}
		if at.Host != "" && strings.EqualFold(at.Host, u.Hostname()) {
			return true, nil
		}
	}
	return false, nil
}

// byCode links the subscription of a code, which is good for the account that came with it first.
func (l *Linking) byCode(ctx context.Context, tgID int64, code string) (*Link, error) {
	user, err := l.d.UserOfCode(ctx, code)
	switch {
	case errors.Is(err, tgate.ErrLinkExpired):
		return &Link{Result: Expired}, nil
	case errors.Is(err, tgate.ErrLinkInvalid):
		return &Link{Result: Invalid}, nil
	case err != nil:
		return nil, fmt.Errorf("holder: the subscription of a code: %w", err)
	}
	// By its bytes: the last letter of a code has bits to spare, so one code is written in many ways.
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		return &Link{Result: Invalid}, nil //nolint:nilerr // what does not decode is no code, and no failure
	}
	sum := sha256.Sum256(raw)
	first, err := l.d.Q.UseTgLinkCode(ctx, db.UseTgLinkCodeParams{CodeSha256: hex.EncodeToString(sum[:]), TgID: tgID, Until: l.d.Now().Add(tgate.LinkTTL).Unix()})
	if err != nil {
		return nil, fmt.Errorf("holder: note who came with a code: %w", err)
	}
	if first != tgID {
		return &Link{Result: Expired}, nil
	}
	return l.link(ctx, tgID, user, events.LinkedByCode)
}

// link ties the subscription to the account, or has its owner asked.
func (l *Linking) link(ctx context.Context, tgID, userID int64, via string) (*Link, error) {
	done, err := l.d.Links.Link(ctx, tgID, userID, via)
	if errors.Is(err, domain.ErrNotFound) {
		return &Link{Result: Invalid}, nil // removed since
	}
	if err != nil {
		return nil, fmt.Errorf("holder: link a subscription: %w", err)
	}
	link := &Link{User: userID}
	switch done.Status {
	case tglink.Already:
		link.Result = Already
	case tglink.Limit:
		link.Result = Limit
	case tglink.Taken:
		link.Result = Busy
		if l.d.Owners != nil {
			if link.Result, err = l.d.Owners.Ask(ctx, userID, done.Owner, tgID); err != nil {
				return nil, fmt.Errorf("holder: ask the owner of a subscription: %w", err)
			}
		}
	default:
		link.Result = Linked
	}
	return link, nil
}

// hasWords: something is said in s besides punctuation.
func hasWords(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

// started is the update with /start for its text; the rest of it stays as Telegram sent it, but for
// what tells of the text before.
func started(up tgapi.Update, link *Link, err error) (tgapi.Update, *Link, error) {
	if err != nil {
		return up, nil, err
	}
	var whole, message map[string]json.RawMessage
	if json.Unmarshal(up.Raw, &whole) != nil || json.Unmarshal(whole["message"], &message) != nil {
		return up, nil, errNoObject
	}
	delete(message, "link_preview_options")
	message["text"] = json.RawMessage(`"` + bareStart + `"`)
	message["entities"] = json.RawMessage(fmt.Sprintf(`[{"offset":0,"length":%d,"type":"bot_command"}]`, len(bareStart)))
	if whole["message"], err = json.Marshal(message); err != nil {
		return up, nil, errNoObject
	}
	raw, err := json.Marshal(whole)
	if err != nil {
		return up, nil, errNoObject
	}
	var changed tgapi.Update
	if json.Unmarshal(raw, &changed) != nil {
		return up, nil, errNoObject
	}
	return changed, link, nil
}
