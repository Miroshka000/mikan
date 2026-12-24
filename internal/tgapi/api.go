// Package tgapi is the Telegram Bot API client the panel and the bot addon share (the
// calls, the types of updates, messages and keyboards), the outbox that paces sending, and
// the bot's channel setup.
package tgapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"mikan/internal/httpjson"
	"mikan/internal/textutil"
)

// DefaultAPI is Telegram's Bot API; tests point the bot at a fake one.
const DefaultAPI = "https://api.telegram.org"

// Client calls the Bot API with one token.
type Client struct {
	base  string
	token string
	hc    *http.Client
	// How long a call may take: a long poll holds its request for pollTimeout and gets
	// this much on top, any other call only this much, an answer to a pre-checkout query
	// preCheckoutTimeout, which Telegram's ten seconds leave it.
	callTimeout time.Duration
}

// callTimeout is a call's time, getUpdates apart. Telegram answers in a fraction of it;
// past it the way there is down, and a call that hangs holds a worker of the outbox.
const callTimeout = 15 * time.Second

// preCheckoutTimeout: Telegram cancels the payment of a query not answered within ten
// seconds, so the answer is not worth waiting for past eight.
const preCheckoutTimeout = 8 * time.Second

// NewClient: rt is the way to Telegram (see tgate's route.go); nil goes straight.
func NewClient(base, token string, rt http.RoundTripper) *Client {
	if base == "" {
		base = DefaultAPI
	}
	// No timeout on the client as a whole: each call sets its own (see call).
	return &Client{base: strings.TrimRight(base, "/"), token: token, hc: &http.Client{Transport: rt}, callTimeout: callTimeout}
}

// APIError is Telegram's refusal. Code 403 means the user blocked the bot; 429 carries
// RetryAfter.
type APIError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("telegram %d: %s", e.Code, e.Description) }

// ErrUnreachable: the Bot API did not answer.
var ErrUnreachable = errors.New("telegram unreachable")

func (c *Client) call(parent context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	timeout := c.callTimeout
	switch method {
	case "getUpdates":
		timeout += pollTimeout
	case "answerPreCheckoutQuery":
		timeout = min(timeout, preCheckoutTimeout)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(parent, req, out)
}

// unreachable is the error of a request that got no answer: the caller's own when its
// context ended, else ErrUnreachable. The error text would carry the URL, and the URL the
// token: only the cause is kept.
func unreachable(parent context.Context, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("%w: %v", ErrUnreachable, err)
}

// do sends a request made for the Bot API and reads its answer into out.
func (c *Client) do(parent context.Context, req *http.Request, out any) error {
	resp, err := c.hc.Do(req)
	if err != nil {
		return unreachable(parent, err)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	// The Bot API words its refusals in the body too: the status is not looked at. A batch of
	// updates is its longest answer, far below the limit.
	if err := httpjson.Decode(resp.Body, 16<<20, &r); err != nil {
		return fmt.Errorf("%w: HTTP %d is not a Bot API answer", ErrUnreachable, resp.StatusCode)
	}
	if !r.OK {
		return &APIError{Code: r.ErrorCode, Description: r.Description, RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// documentTimeout: a file goes up in one request, which over a slow way to Telegram (a
// node, a proxy) takes longer than a message.
const documentTimeout = 2 * time.Minute

// MaxDocument is the largest file a bot may send.
const MaxDocument = 50 << 20

// SendDocument sends size bytes from file to a chat as a document named name, with a
// caption under it. The body is read from file as it goes up, with its exact length: the
// file is never held in memory.
func (c *Client) SendDocument(parent context.Context, chat int64, name string, file io.Reader, size int64, caption string) (Message, error) {
	if size > MaxDocument {
		return Message{}, fmt.Errorf("a document of %d bytes is over the %d a bot may send", size, MaxDocument)
	}
	// The parts before the file and the closing boundary after it, written by the same
	// multipart writer so they fit together.
	var head bytes.Buffer
	w := multipart.NewWriter(&head)
	_ = w.WriteField("chat_id", strconv.FormatInt(chat, 10))
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	if _, err := w.CreateFormFile("document", name); err != nil {
		return Message{}, err
	}
	prefix := append([]byte(nil), head.Bytes()...)
	head.Reset()
	if err := w.Close(); err != nil {
		return Message{}, err
	}
	trailer := head.Bytes()
	ctx, cancel := context.WithTimeout(parent, documentTimeout)
	defer cancel()
	body := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(file, size), bytes.NewReader(trailer))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/sendDocument", body)
	if err != nil {
		return Message{}, err
	}
	req.ContentLength = int64(len(prefix)) + size + int64(len(trailer))
	req.Header.Set("Content-Type", w.FormDataContentType())
	var m Message
	return m, c.do(parent, req, &m)
}

// User is a Telegram account.
type User struct {
	ID           int64  `json:"id"`
	IsBot        bool   `json:"is_bot"`
	FirstName    string `json:"first_name"`
	Username     string `json:"username"`
	LanguageCode string `json:"language_code"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type Message struct {
	MessageID int64  `json:"message_id"`
	From      *User  `json:"from"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text"`
	// Entities mark up Text: the premium emoji an admin sends with /emoji are among them.
	Entities []MessageEntity `json:"entities,omitempty"`
	// SuccessfulPayment: a Stars invoice was paid (a service message from Telegram).
	SuccessfulPayment *SuccessfulPayment `json:"successful_payment"`
	// RefundedPayment: a Stars payment was refunded (a service message from Telegram).
	RefundedPayment *RefundedPayment `json:"refunded_payment"`
	// Photo is a picture sent, in its sizes (largest last); Document a file, a picture
	// sent as one included (a top-up's screenshot).
	Photo    []PhotoSize `json:"photo,omitempty"`
	Document *Document   `json:"document,omitempty"`
}

// MessageEntity marks a part of a message's text, by an offset and a length in UTF-16 code
// units, as Telegram counts them.
type MessageEntity struct {
	Type          string `json:"type"`
	Offset        int    `json:"offset"`
	Length        int    `json:"length"`
	CustomEmojiID string `json:"custom_emoji_id,omitempty"`
}

// CustomEmoji is a premium emoji of a message: its id, and the plain emoji that stands for it
// where it cannot show.
type CustomEmoji struct{ ID, Emoji string }

// CustomEmoji are the premium emoji of the message's text in order, each once.
func (m *Message) CustomEmoji() []CustomEmoji {
	units := utf16.Encode([]rune(m.Text))
	var out []CustomEmoji
	seen := map[string]bool{}
	for _, e := range m.Entities {
		if e.Type != "custom_emoji" || !customEmojiID(e.CustomEmojiID) || seen[e.CustomEmojiID] || e.Offset < 0 || e.Length <= 0 || e.Offset+e.Length > len(units) {
			continue
		}
		seen[e.CustomEmojiID] = true
		out = append(out, CustomEmoji{ID: e.CustomEmojiID, Emoji: string(utf16.Decode(units[e.Offset : e.Offset+e.Length]))})
	}
	return out
}

// customEmojiID: a premium emoji's id is a number, at most 19 digits.
func customEmojiID(id string) bool {
	if id == "" || len(id) > 19 {
		return false
	}
	for _, c := range []byte(id) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// FileUniqueID, of a photo and of a document, stays the same in a forward and for other bots, while
// a file has many ids.
type PhotoSize struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     int64  `json:"file_size,omitempty"`
}

type Document struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	MimeType     string `json:"mime_type,omitempty"`
	FileSize     int64  `json:"file_size,omitempty"`
}

// Picture is the file id of the picture a message carries: its largest photo, or a document
// that is an image; "" for none.
func (m *Message) Picture() string {
	id, _ := m.PictureFile()
	return id
}

// PictureFile is Picture with the id the file keeps when it is forwarded or sent again.
func (m *Message) PictureFile() (id, unique string) {
	if n := len(m.Photo); n > 0 {
		return m.Photo[n-1].FileID, m.Photo[n-1].FileUniqueID
	}
	if d := m.Document; d != nil && strings.HasPrefix(d.MimeType, "image/") {
		return d.FileID, d.FileUniqueID
	}
	return "", ""
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	UpdateID         int64             `json:"update_id"`
	Message          *Message          `json:"message"`
	CallbackQuery    *CallbackQuery    `json:"callback_query"`
	PreCheckoutQuery *PreCheckoutQuery `json:"pre_checkout_query"`
	// Raw is the update as Telegram sent it: a bot addon gets it whole, with what these
	// types leave out.
	Raw json.RawMessage `json:"-"`
}

func (u *Update) UnmarshalJSON(b []byte) error {
	type plain Update
	if err := json.Unmarshal(b, (*plain)(u)); err != nil {
		return err
	}
	u.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// Button is an inline keyboard button: one of callback data, a link, the Mini App or a text
// to copy.
type Button struct {
	Text string `json:"text"`
	// IconCustomEmojiID is a premium emoji before the text (Bot API 9.4): it shows for a bot
	// whose owner has Telegram Premium. A button Telegram refuses for it goes again without
	// it (withoutCustomEmoji).
	IconCustomEmojiID string `json:"icon_custom_emoji_id,omitempty"`
	// Style is the colour of the button: primary, success or danger; "" for the app's own.
	Style        string  `json:"style,omitempty"`
	CallbackData string  `json:"callback_data,omitempty"`
	URL          string  `json:"url,omitempty"`
	WebApp       *WebApp `json:"web_app,omitempty"`
	// CopyText goes to the clipboard at a tap.
	CopyText *CopyText `json:"copy_text,omitempty"`
}

type CopyText struct {
	Text string `json:"text"`
}

type WebApp struct {
	URL string `json:"url"`
}

type Keyboard struct {
	InlineKeyboard [][]Button `json:"inline_keyboard"`
}

// withoutIcons is a copy of the keyboard with no premium emoji on its buttons; nil when it
// had none.
func (k *Keyboard) withoutIcons() *Keyboard {
	if k == nil {
		return nil
	}
	var out *Keyboard
	for i, row := range k.InlineKeyboard {
		for j, b := range row {
			if b.IconCustomEmojiID == "" {
				continue
			}
			if out == nil {
				out = &Keyboard{InlineKeyboard: make([][]Button, len(k.InlineKeyboard))}
				for r := range k.InlineKeyboard {
					out.InlineKeyboard[r] = slices.Clone(k.InlineKeyboard[r])
				}
			}
			out.InlineKeyboard[i][j].IconCustomEmojiID = ""
		}
	}
	return out
}

// Me is getMe: the token's bot.
func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	err := c.call(ctx, "getMe", struct{}{}, &u)
	return u, err
}

// ChatMember is getChatMember's answer: an account's place in a chat.
type ChatMember struct {
	// Status is creator, administrator, member, restricted, left or kicked.
	Status string `json:"status"`
	// IsMember: a restricted account is still in the chat.
	IsMember bool `json:"is_member"`
	// CanPostMessages is an administrator's right to post in a channel, CanSendMessages a restricted
	// account's to write in a group.
	CanPostMessages bool `json:"can_post_messages"`
	CanSendMessages bool `json:"can_send_messages"`
}

// In: the account is in the chat, whatever its rights there.
func (m ChatMember) In() bool {
	switch m.Status {
	case "creator", "administrator", "member":
		return true
	case "restricted":
		return m.IsMember
	}
	return false
}

// ChatMember is getChatMember: where user is in chat, a numeric id or @username. In a
// channel only its admins may ask.
func (c *Client) ChatMember(ctx context.Context, chat string, user int64) (ChatMember, error) {
	var m ChatMember
	err := c.call(ctx, "getChatMember", map[string]any{"chat_id": chat, "user_id": user}, &m)
	return m, err
}

// pollTimeout: how long getUpdates waits for news.
const pollTimeout = 50 * time.Second

func (c *Client) Updates(ctx context.Context, offset int64) ([]Update, error) {
	var ups []Update
	err := c.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": int(pollTimeout / time.Second),
		"allowed_updates": []string{"message", "callback_query", "pre_checkout_query"}}, &ups)
	return ups, err
}

// Confirm tells that the updates below offset are done with, as the next Updates would: for a bot that
// stops and asks for no more. Those behind them stay for its next start.
func (c *Client) Confirm(ctx context.Context, offset int64) error {
	return c.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 0, "limit": 1}, nil)
}

// Send posts an HTML message; kb may be nil. A silent one arrives without a sound.
func (c *Client) Send(ctx context.Context, chat int64, text string, kb *Keyboard, silent bool) (Message, error) {
	var m Message
	in := htmlText(chat, text)
	if silent {
		in["disable_notification"] = true
	}
	if kb != nil {
		in["reply_markup"] = kb
	}
	err := c.post(ctx, "sendMessage", in, "text", &m)
	return m, err
}

// post makes a request whose field is an HTML text of the admin's make-up. What Telegram
// refuses of it goes again with less rather than not at all: without the premium emoji
// first (an id Telegram does not know), then as plain text.
func (c *Client) post(ctx context.Context, method string, in map[string]any, field string, out any) error {
	text, _ := in[field].(string)
	err := c.call(ctx, method, in, out)
	if emojiRefused(err) && withoutCustomEmoji(in, field) {
		err = c.call(ctx, method, in, out)
	}
	if unparsable(err) {
		in[field] = PlainText(text)
		delete(in, "parse_mode")
		err = c.call(ctx, method, in, out)
	}
	return err
}

// unparsable: Telegram refused the message's HTML. The admin's texts are made to parse
// (markdown.go); should one still not, it goes as plain text instead of not at all.
func unparsable(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == 400 && strings.Contains(strings.ToLower(ae.Description), "can't parse entities")
}

// emojiRefused: Telegram refused what a request holds, not the message being the same again.
// A premium emoji it does not take may be why.
func emojiRefused(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == 400 && !strings.Contains(ae.Description, "message is not modified")
}

// tgEmoji is a premium emoji of the HTML text (bottext/markdown.go), with its plain emoji.
var tgEmoji = regexp.MustCompile(`<tg-emoji emoji-id="[0-9]+">([^<]*)</tg-emoji>`)

// withoutCustomEmoji takes the premium emoji out of a request: each of the text's gives way
// to its plain emoji, the buttons lose theirs. false: it had none.
func withoutCustomEmoji(in map[string]any, field string) bool {
	changed := false
	if s, ok := in[field].(string); ok && tgEmoji.MatchString(s) {
		in[field] = tgEmoji.ReplaceAllString(s, "$1")
		changed = true
	}
	if kb, ok := in["reply_markup"].(*Keyboard); ok {
		if plain := kb.withoutIcons(); plain != nil {
			in["reply_markup"] = plain
			changed = true
		}
	}
	return changed
}

// PlainText is what an HTML message reads as text: for the rare text Telegram still
// refuses, sent again without formatting rather than not at all.
func PlainText(s string) string {
	var out strings.Builder
	for {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			break
		}
		out.WriteString(s[:i])
		j := strings.IndexByte(s[i:], '>')
		if j < 0 {
			s = s[i+1:]
			continue
		}
		s = s[i+j+1:]
	}
	out.WriteString(s)
	return html.UnescapeString(out.String())
}

// SendTo is Send for a Telegram channel target: its numeric chat id or @username.
func (c *Client) SendTo(ctx context.Context, chat string, text string, silent bool) (Message, error) {
	var m Message
	in := htmlText(chat, text)
	if silent {
		in["disable_notification"] = true
	}
	err := c.call(ctx, "sendMessage", in, &m)
	return m, err
}

// SendToTopic is SendTo for a group, into its topic thread (message_thread_id) when thread
// is not 0. Text Telegram cannot parse goes as plain text, as Send's does.
func (c *Client) SendToTopic(ctx context.Context, chat string, thread int64, text string) (Message, error) {
	var m Message
	in := htmlText(chat, text)
	if thread != 0 {
		in["message_thread_id"] = thread
	}
	err := c.post(ctx, "sendMessage", in, "text", &m)
	return m, err
}

// EditTo edits a message in a channel identified by numeric id or @username.
func (c *Client) EditTo(ctx context.Context, chat string, msg int64, text string) error {
	in := htmlText(chat, text)
	in["message_id"] = msg
	return notModified(c.call(ctx, "editMessageText", in, nil))
}

// PinTo pins a channel message without notifying subscribers.
func (c *Client) PinTo(ctx context.Context, chat string, msg int64) error {
	return c.call(ctx, "pinChatMessage", map[string]any{"chat_id": chat, "message_id": msg, "disable_notification": true}, nil)
}

// Edit replaces a message's text and buttons. An edit to the same content is not an error.
func (c *Client) Edit(ctx context.Context, chat, msg int64, text string, kb *Keyboard) error {
	in := htmlText(chat, text)
	in["message_id"] = msg
	if kb != nil {
		in["reply_markup"] = kb
	}
	return notModified(c.post(ctx, "editMessageText", in, "text", nil))
}

// notModified: an edit to the same content is no error.
func notModified(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && strings.Contains(ae.Description, "message is not modified") {
		return nil
	}
	return err
}

// htmlText is the start of a request that sends or edits an HTML text in chat (a numeric id
// or a channel's @username), with no link preview.
func htmlText(chat any, text string) map[string]any {
	return map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML", "link_preview_options": map[string]any{"is_disabled": true}}
}

func (c *Client) Delete(ctx context.Context, chat, msg int64) error {
	return c.call(ctx, "deleteMessage", map[string]any{"chat_id": chat, "message_id": msg}, nil)
}

// Answer stops the spinner on a pressed button; text, when set, pops up briefly.
func (c *Client) Answer(ctx context.Context, id, text string) error {
	in := map[string]any{"callback_query_id": id}
	if text != "" {
		in["text"] = text
	}
	return c.call(ctx, "answerCallbackQuery", in, nil)
}

// DropWebhook switches the bot to polling: a webhook left by another service would make
// every getUpdates fail.
func (c *Client) DropWebhook(ctx context.Context) error {
	return c.call(ctx, "deleteWebhook", map[string]any{"drop_pending_updates": false}, nil)
}

// SetCommands shows /start in the command menu.
func (c *Client) SetCommands(ctx context.Context, desc string) error {
	return c.call(ctx, "setMyCommands", map[string]any{"commands": []map[string]string{{"command": "start", "description": desc}}}, nil)
}

// DeleteCommands takes the command menu off for the users of the language lang, or with "" for those of
// every language without a menu of its own.
func (c *Client) DeleteCommands(ctx context.Context, lang string) error {
	in := map[string]any{}
	if lang != "" {
		in["language_code"] = lang
	}
	return c.call(ctx, "deleteMyCommands", in, nil)
}

// ResetMenuButton puts Telegram's own button next to the input field of every private chat again.
func (c *Client) ResetMenuButton(ctx context.Context) error {
	return c.call(ctx, "setChatMenuButton", map[string]any{"menu_button": map[string]any{"type": "default"}}, nil)
}

// SetMenuButton puts the Mini App next to the input field of every private chat (url
// empty: back to the command list).
func (c *Client) SetMenuButton(ctx context.Context, text, url string) error {
	btn := map[string]any{"type": "commands"}
	if url != "" {
		btn = map[string]any{"type": "web_app", "text": text, "web_app": map[string]string{"url": url}}
	}
	return c.call(ctx, "setChatMenuButton", map[string]any{"menu_button": btn}, nil)
}

// MenuButton is the Mini App button of the private chats: its text and link, "" for both
// while the chats show the command list.
func (c *Client) MenuButton(ctx context.Context) (text, url string, err error) {
	var out struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		WebApp struct {
			URL string `json:"url"`
		} `json:"web_app"`
	}
	if err := c.call(ctx, "getChatMenuButton", map[string]any{}, &out); err != nil {
		return "", "", err
	}
	if out.Type != "web_app" {
		return "", "", nil
	}
	return out.Text, out.WebApp.URL, nil
}

// SuccessfulPayment is what Telegram reports after a Stars payment.
type SuccessfulPayment struct {
	Currency       string `json:"currency"`
	TotalAmount    int64  `json:"total_amount"`
	InvoicePayload string `json:"invoice_payload"`
	ChargeID       string `json:"telegram_payment_charge_id"`
}

// RefundedPayment is what Telegram reports after a Stars payment is refunded, by the bot
// or by Telegram itself.
type RefundedPayment struct {
	Currency       string `json:"currency"`
	TotalAmount    int64  `json:"total_amount"`
	InvoicePayload string `json:"invoice_payload"`
	ChargeID       string `json:"telegram_payment_charge_id"`
}

// PreCheckoutQuery asks the bot to confirm a payment within ten seconds.
type PreCheckoutQuery struct {
	ID             string `json:"id"`
	From           User   `json:"from"`
	Currency       string `json:"currency"`
	TotalAmount    int64  `json:"total_amount"`
	InvoicePayload string `json:"invoice_payload"`
}

// InvoiceLink makes a link to pay in Telegram Stars (XTR, no provider token).
func (c *Client) InvoiceLink(ctx context.Context, title, description, payload string, stars int64) (string, error) {
	var link string
	err := c.call(ctx, "createInvoiceLink", map[string]any{"title": textutil.ClipRunes(title, 32), "description": textutil.ClipRunes(description, 255), "payload": payload,
		"currency": "XTR", "prices": []map[string]any{{"label": textutil.ClipRunes(title, 32), "amount": stars}}}, &link)
	return link, err
}

// AnswerPreCheckout lets the payment go ahead, or refuses it with a reason the buyer sees.
func (c *Client) AnswerPreCheckout(ctx context.Context, id string, ok bool, reason string) error {
	in := map[string]any{"pre_checkout_query_id": id, "ok": ok}
	if !ok {
		in["error_message"] = reason
	}
	return c.call(ctx, "answerPreCheckoutQuery", in, nil)
}

// RefundStars returns a Stars payment.
func (c *Client) RefundStars(ctx context.Context, user int64, chargeID string) error {
	err := c.call(ctx, "refundStarPayment", map[string]any{"user_id": user, "telegram_payment_charge_id": chargeID}, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && strings.Contains(strings.ToUpper(apiErr.Description), "CHARGE_ALREADY_REFUNDED") {
		return nil
	}
	return err
}

// Forward makes a call of the Bot API as an addon put it (the Bot API proxy): the body as it
// came, with its content type, and Telegram's answer as it is. Only a way to Telegram that
// fails is an error; a refusal comes back in the answer, and as an *APIError when it is a
// 429, so the outbox waits it out. The token never leaves this client.
func (c *Client) Forward(parent context.Context, method, contentType string, body []byte) (int, []byte, error) {
	return c.ForwardFrom(parent, method, contentType, func() io.Reader { return bytes.NewReader(body) }, int64(len(body)))
}

// ForwardFrom is Forward of a body of size bytes that is not held in memory: open reads it from its
// beginning, once more when the connection turns out to be closed before the call went.
func (c *Client) ForwardFrom(parent context.Context, method, contentType string, open func() io.Reader, size int64) (int, []byte, error) {
	timeout := c.callTimeout
	if strings.HasPrefix(contentType, "multipart/") {
		timeout = documentTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, open())
	if err != nil {
		return 0, nil, unreachable(parent, err)
	}
	req.ContentLength = size
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(open()), nil }
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, unreachable(parent, err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		var r struct {
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter int `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(answer, &r)
		return resp.StatusCode, answer, &APIError{Code: 429, Description: r.Description, RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	return resp.StatusCode, answer, nil
}

// maxAnswer bounds an answer of the Bot API read for an addon.
const maxAnswer = 4 << 20

// MaxPhoto bounds a file the panel downloads from Telegram (a top-up's screenshot): the Bot
// API serves files up to 20 MB.
const MaxPhoto = 20 << 20

// File downloads a file a user sent the bot, by its file_id: getFile, then the file at
// /file/bot<token>/<path>. The token stays in this client.
func (c *Client) File(parent context.Context, fileID string) ([]byte, error) {
	var f struct {
		FilePath string `json:"file_path"`
		FileSize int64  `json:"file_size"`
	}
	if err := c.call(parent, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
		return nil, err
	}
	if f.FilePath == "" || f.FileSize > MaxPhoto {
		return nil, &APIError{Code: 400, Description: "no such file, or too large"}
	}
	ctx, cancel := context.WithTimeout(parent, documentTimeout)
	defer cancel()
	body, _, err := c.Download(ctx, f.FilePath)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, MaxPhoto+1))
}

// Download opens the file at path, which getFile gave; the caller closes it, and ctx bounds the reading
// too. size is -1 when Telegram does not tell it. An *APIError is Telegram's refusal.
func (c *Client) Download(ctx context.Context, path string) (body io.ReadCloser, size int64, err error) {
	escaped := (&url.URL{Path: "/" + path}).EscapedPath()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+escaped, nil)
	if err != nil {
		return nil, 0, unreachable(ctx, err)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, unreachable(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, 0, &APIError{Code: resp.StatusCode, Description: "the file is not served"}
	}
	return resp.Body, resp.ContentLength, nil
}

// SendPhoto sends a picture the bot already has (its file_id) with an HTML caption.
func (c *Client) SendPhoto(ctx context.Context, chat int64, fileID, caption string) (Message, error) {
	var m Message
	in := map[string]any{"chat_id": chat, "photo": fileID, "caption": caption, "parse_mode": "HTML"}
	err := c.post(ctx, "sendPhoto", in, "caption", &m)
	return m, err
}
