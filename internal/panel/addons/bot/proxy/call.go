package proxy

import (
	"context"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/tgtext"
)

// Parser reads the calls. It is safe for concurrent use.
type Parser struct {
	dir   string
	slots *slots
	// large are the turns of the calls over maxShort: one at a time.
	large *slots
}

// NewParser keeps the files of the calls in dir while they are in progress. dir is the Parser's
// alone: it is emptied here.
func NewParser(dir string) (*Parser, error) {
	if err := emptied(dir); err != nil {
		return nil, err
	}
	return &Parser{dir: dir, slots: newSlots(maxUploads, maxUploadsEach), large: newSlots(1, 1)}, nil
}

// Target is what a call is about. What it names is the caller's to check against the database.
type Target struct {
	Method string
	// Chat is where the call goes and Kind what a chat with such a number is: Contacts a private one,
	// Granted a group or a channel. Both are zero for a method that has no chat.
	Chat int64
	Kind rules.Chat
	// Thread is message_thread_id, 0 for none.
	Thread int64
	// Messages are those the call edits, deletes, pins or replies to: each must be in the ledger, from
	// one of its Sources.
	Messages []Message
	// FileIDs are the files the call names by their id: none may be a picture of the panel's own
	// (echo.Media).
	FileIDs []string
	// CallbackQuery is the press the call answers.
	CallbackQuery string
	// Makes is how many messages the call sends, the ones that may spend messages_per_day: 0 for an
	// edit, several for an album.
	Makes int
}

// Message is a message of Target.Chat that a call names.
type Message struct {
	ID      int64
	Sources []rules.Source
}

// Call is a call that keeps the rules of its method. One goroutine works with it.
type Call struct {
	Target
	// Params are the parameters as they are read: an int64 for an integer, a chat or a message, a
	// bool for a flag, a string or a json.Number, []any, map[string]any. The texts, the addresses and
	// the placeholders in them are as the addon wrote them until Check, and nil after it.
	Params map[string]any

	method rules.Method
	texts  []text
	said   []said
	fields []field
	// misplaced is the first fault of a placeholder. It is told by Check: a chat that is closed or a
	// message of somebody else's is told of before (bot_methods.yaml, checks).
	misplaced error

	uploads []*upload // those the parameters name
	disk    *spool
	release func() // of the slot of a call with files, nil without one
	turn    func() // ends the turn of a large call, nil without one
}

// field is a value that is one address or one placeholder.
type field struct {
	path string
	raw  string
	use  links.Use
	// placeholder is what raw is; the zero one: raw is an address.
	placeholder values.Placeholder
	// message is the number of the message in an album.
	message int
	set     func(string)
}

// said is the text of a button that sends it as the subscriber's own message.
type said struct{ path, text string }

// Parse reads a call of method, which the installation iid made by r. A call with files waits for its
// turn first, and ends with the cause of r's context when that ends. So does a large one, which holds
// its turn until Forget. Close is to be called when the call is over, sent or not.
func (p *Parser) Parse(iid, method string, r *http.Request) (*Call, error) {
	rule, ok := rules.Methods[method]
	if !ok {
		return nil, Refuse(addonauth.CodeBotMethodDenied, shown(method)+" is not a method an add-on may call")
	}
	ctx := r.Context()
	c := &Call{Target: Target{Method: method}, method: rule, disk: &spool{dir: p.dir}}
	if contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); contentType == contentMultipart {
		var err error
		if c.release, err = p.slots.take(ctx, iid); err != nil {
			return nil, err
		}
	}
	if err := c.read(r, func() (err error) {
		if method == methodUpdates {
			// It is read before it is known who holds the bot (Handler.serve), and an add-on that does not
			// must not stand in the way of the holder's calls.
			return tooLarge()
		}
		if c.turn == nil {
			c.turn, err = p.large.within(ctx, iid, largeLimit)
		}
		return err
	}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Forget drops what the call was read into, some fifty times its body at worst, and ends the turn of a
// large one: a call that waits for its chat or for an update holds neither. Target stays.
func (c *Call) Forget() {
	c.Params, c.texts, c.fields = nil, nil, nil
	if c.turn != nil {
		c.turn()
		c.turn = nil
	}
}

// Close drops the files of the call. What Check gave cannot be read any more.
func (c *Call) Close() error {
	c.Forget()
	err := c.disk.close()
	if c.release != nil {
		c.release()
		c.release = nil
	}
	return err
}

func (c *Call) read(r *http.Request, large func() error) error {
	q, err := readRequest(r, c.disk, large)
	if err != nil {
		return err
	}
	read := &reader{call: c, files: q.files}
	read.ownFiles(q.params)
	whole := rules.Param{Fields: c.method.Params, Denied: rules.Denied}
	if _, err := read.names("", whole, q.params); err != nil {
		return err
	}
	if err := c.readChat(q.params); err != nil {
		return err
	}
	if err := unfold(c.method.Params, q.params); err != nil {
		return err
	}
	if err := c.named(q.params); err != nil {
		return err
	}
	if c.Params, err = read.object("", whole, q.params); err != nil {
		return err
	}
	if c.method.Message {
		c.Makes = 1
		if album, ok := c.Params["media"].([]any); ok {
			c.Makes = len(album)
		}
	}
	c.detach()
	return read.allNamed()
}

// detach copies what Target keeps of the request: a word of a form is a part of its whole body, which would
// be held for as long as the call is.
func (c *Call) detach() {
	c.CallbackQuery = strings.Clone(c.CallbackQuery)
	for i, id := range c.FileIDs {
		c.FileIDs[i] = strings.Clone(id)
	}
}

// readChat reads where the call goes, by the parameter of rules.KindChat.
func (c *Call) readChat(params map[string]any) error {
	name := fieldOf(c.method.Params, rules.KindChat)
	if name == "" {
		return nil
	}
	written, ok := scalar(params[name])
	if !ok || written == "" {
		return badRequest("%s is empty", name)
	}
	id, err := strconv.ParseInt(written, 10, 64)
	if err != nil || id == 0 {
		return Refuse(addonauth.CodeChatDenied, name+" must be the number of a chat, a @name is not taken")
	}
	c.Chat, c.Kind = id, rules.Contacts
	if id < 0 {
		c.Kind = rules.Granted
	}
	if !slices.Contains(c.method.Chats, c.Kind) {
		return Refuse(addonauth.CodeChatDenied, c.Method+" is for private chats alone")
	}
	return nil
}

// named refuses a call without the message it is for: Telegram would take the last one pinned, whoever
// it is from.
func (c *Call) named(params map[string]any) error {
	for name, rule := range c.method.Params {
		if rule.Kind == rules.KindMessage && params[name] == nil {
			return badRequest("%s is empty", name)
		}
	}
	return nil
}

// Policy tells which addresses a message may have: *links.Policy.
type Policy interface {
	Check(ctx context.Context, raw string, use links.Use) (string, error)
	CheckLink(ctx context.Context, l tgtext.Link) (string, error)
}

// Checks is what Check asks. Both are required.
type Checks struct {
	// Links is the policy of the calling installation's messages to chat (links.Policies.For). It is
	// asked for once in a call, and only when there is an address in it.
	Links func(ctx context.Context, chat links.Chat) (Policy, error)
	// Values may go to the network: Check is not for a transaction.
	Values *values.Resolver
}

// Check puts the values in the place of the placeholders, checks the addresses and the lengths, and
// makes the body for Telegram. It is called once: the body is all that is left of the call then (Forget).
func (c *Call) Check(ctx context.Context, deps Checks) (*Outgoing, error) {
	if c.misplaced != nil {
		return nil, c.misplaced
	}
	k := &checker{call: c, deps: deps}
	filled, err := k.resolve(ctx)
	if err != nil {
		return nil, refusal("", err)
	}
	texts := make([]tgtext.Text, len(c.texts))
	if err := k.addresses(ctx, texts); err != nil {
		return nil, err
	}
	for i, t := range c.texts {
		full, err := values.Expand(texts[i], t.rule, filled)
		if err != nil {
			return nil, refusal(t.path, err)
		}
		t.set(full)
	}
	pictures, err := c.fill(filled)
	if err != nil {
		return nil, err
	}
	if _, ok := c.method.Params[fieldPreview]; ok && len(filled) > 0 {
		// Telegram would fetch the page of a subscription to show it.
		c.Params[fieldPreview] = map[string]any{"is_disabled": true}
	}
	out, err := c.outgoing(filled, pictures)
	c.Forget()
	return out, err
}

// fill puts the values in the place of the fields that are placeholders. The picture of a QR code
// goes as a file.
func (c *Call) fill(filled values.Values) ([]Picture, error) {
	var pictures []Picture
	for _, f := range c.fields {
		switch f.placeholder.Name {
		case "":
		case subQR:
			png, err := filled.QR(f.placeholder)
			if err != nil {
				return nil, err
			}
			f.set(c.attach(picture(png)))
			pictures = append(pictures, Picture{User: f.placeholder.User, Message: f.message})
		default:
			f.set(filled[f.placeholder])
		}
	}
	return pictures, nil
}

// checker is Check in progress.
type checker struct {
	call   *Call
	deps   Checks
	policy Policy // nil until there is an address
}

// subQR is the placeholder of a picture (rules.Placeholders).
const subQR = "sub_qr"

// resolve reads the values of all the placeholders of the call at once.
func (k *checker) resolve(ctx context.Context) (values.Values, error) {
	var list []values.Placeholder
	for _, t := range k.call.texts {
		list = append(list, t.placeholders...)
	}
	for i := range k.call.fields {
		f := &k.call.fields[i]
		if f.placeholder.Name == subQR && f.placeholder.User == 0 {
			// A picture is remembered by its subscription (Picture), so the current one gets its number.
			var err error
			if f.placeholder.User, err = k.current(ctx); err != nil {
				return nil, err
			}
		}
		if f.placeholder.Name != "" {
			list = append(list, f.placeholder)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	return k.deps.Values.Resolve(ctx, values.Chat{Kind: k.call.Kind, ID: k.call.Chat}, list)
}

// current is the subscription a placeholder without a number is of, 0 when the chat has none; Resolve
// has the words for that.
func (k *checker) current(ctx context.Context) (int64, error) {
	if k.call.Kind != rules.Contacts {
		return 0, nil
	}
	own, err := k.deps.Values.Subscriptions.ListPlaceholderSubscriptions(ctx, k.call.Chat)
	if err != nil || len(own) == 0 {
		return 0, err
	}
	return own[0].ID, nil
}

// addresses checks the addresses of the fields and of the texts, and gives the texts as they are with
// the addresses the policy gave and without the links it did not let in.
func (k *checker) addresses(ctx context.Context, texts []tgtext.Text) error {
	for _, f := range k.call.fields {
		if f.placeholder.Name != "" {
			continue
		}
		clean, err := k.link(ctx, f.raw, f.use)
		if err != nil {
			return refusal(f.path, err)
		}
		f.set(clean)
	}
	for _, s := range k.call.said {
		for _, l := range tgtext.Links(tgtext.Text{Plain: s.text}) {
			// Nothing is changed in it: the holder knows the button by its text.
			if _, err := k.textLink(ctx, l); err != nil {
				return refusal(s.path, err)
			}
		}
	}
	for i, t := range k.call.texts {
		var err error
		if texts[i], err = k.text(ctx, t); err != nil {
			return refusal(t.path, err)
		}
	}
	return nil
}

// link checks the address of a field, textLink one in a text.
func (k *checker) link(ctx context.Context, raw string, use links.Use) (string, error) {
	if err := k.askPolicy(ctx); err != nil {
		return "", err
	}
	return k.policy.Check(ctx, raw, use)
}

func (k *checker) textLink(ctx context.Context, l tgtext.Link) (string, error) {
	if err := k.askPolicy(ctx); err != nil {
		return "", err
	}
	return k.policy.CheckLink(ctx, l)
}

func (k *checker) askPolicy(ctx context.Context) (err error) {
	if k.policy == nil {
		k.policy, err = k.deps.Links(ctx, links.Chat{Kind: k.call.Kind, ID: k.call.Chat})
	}
	return err
}
