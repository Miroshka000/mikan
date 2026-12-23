package holder

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/events"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/tgapi"
)

// Link is what came of a subscriber's code or address of a subscription (mikan.link). User is the
// subscription; 0: the result names none.
type Link struct {
	Result LinkResult `json:"result"`
	User   int64      `json:"user,omitempty"`
}

// LinkResult is one of link_results of bot_methods.yaml.
type LinkResult string

const (
	Linked   LinkResult = "linked"
	Already  LinkResult = "already"
	Expired  LinkResult = "expired"
	Invalid  LinkResult = "invalid"
	Limit    LinkResult = "limit"
	Asked    LinkResult = "asked"
	Busy     LinkResult = "busy"
	Declined LinkResult = "declined"
)

// Linker acts on the codes and addresses of subscriptions that subscribers send.
type Linker interface {
	// Intercept gives the update as the holder is to get it, its Raw included, and what came of the
	// code or the address; without either the update stays and Link is nil. An update Telegram sends
	// again comes here again.
	Intercept(ctx context.Context, up tgapi.Update) (tgapi.Update, *Link, error)
}

// Presses takes the presses of the panel's own buttons, whose data begins with PanelPrefix.
type Presses interface {
	Press(ctx context.Context, q *tgapi.CallbackQuery) error
}

// scopeHolder is the permission of the one that holds the bot.
const scopeHolder = "bot:holder"

// PanelPrefix begins the data of the panel's own buttons: no addon may set it or see it.
const PanelPrefix = "~"

// Deps are what a Holder asks. All but Client and Reads are required.
type Deps struct {
	Store    *store.Store
	Settings *settings.Settings
	// LinkCode: the panel signed word as a code that links a subscription, expired or not
	// (tgate.Gateway.SignedLinkCode).
	LinkCode func(word string) bool
	// Client asks Telegram as the bot, nil while the bot is off (tgate.Gateway.Client). A nil Client is a
	// panel without one: what a holder put on the bot stays there.
	Client func() *tgapi.Client
	// Reads counts what the holder gets of the people who write to the bot (§6.9); nil counts nothing.
	Reads *activity.Recorder
	Log   *slog.Logger
	Now   func() time.Time
}

// Holder keeps the bot's updates for the installation that holds it, and what that installation may
// name in its calls. It is safe for concurrent use.
type Holder struct {
	d       Deps
	updates *v3store.BotUpdates
	ledger  *Ledger
	redact  *echo.Redactor
	linker  Linker
	presses Presses
	credits *Credits

	news  *events.Hub   // kicked as an update is stored
	looks chan struct{} // has a word in it while Follow has a Look to come to
	calls calls
	// taking is held while the updates nobody held are taken over.
	taking chan struct{}
	failed map[int64]int // tries of an update that cannot be taken over, under taking

	mu       sync.Mutex
	toldFull time.Time

	facing sync.Mutex // held while the face is read and written
	// changing is held while a call to Telegram changes the face (ChangeFace).
	changing chan struct{}
}

// New makes a Holder.
func New(d Deps) *Holder {
	ledger := NewLedger(v3store.NewBotMessages(d.Store.Q), d.Now)
	return &Holder{
		d: d, updates: v3store.NewBotUpdates(d.Store.Q), ledger: ledger,
		redact:  echo.New(echo.Deps{Secrets: d.Store.Q, Ledger: ledger, LinkCode: d.LinkCode}),
		credits: newCredits(d.Now), news: events.NewHub(), looks: make(chan struct{}, 1), calls: calls{of: map[string]map[*call]struct{}{}}, taking: make(chan struct{}, 1), changing: make(chan struct{}, 1), failed: map[int64]int{},
	}
}

// SetLinker plugs in what links subscriptions, before the first update; without it a code comes to
// the holder as a bare /start.
func (h *Holder) SetLinker(l Linker) { h.linker = l }

// SetPresses plugs in what takes the presses of the panel's own buttons, before the first update;
// without it they are dropped.
func (h *Holder) SetPresses(p Presses) { h.presses = p }

// CountRead counts that the installation iid got the personal data of people through the bot.
func (h *Holder) CountRead(iid string, people int) {
	h.d.Reads.Read(iid, scopeHolder, addonauth.SelectorBotContacts, people)
}

// Credits are the calls the updates and the notices give the holder.
func (h *Holder) Credits() *Credits { return h.credits }

// Ledger is what the holder may name in its calls.
func (h *Holder) Ledger() *Ledger { return h.ledger }
