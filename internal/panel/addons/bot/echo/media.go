package echo

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// The marks of a file and what stands for them on a picture of the panel's
// (bot_methods.yaml, redaction.panel_media).
const (
	fieldFileID     = "file_id"
	fieldFileUnique = "file_unique_id"
	fieldMedia      = "mikan_media"
	mediaSubQR      = "sub_qr"
)

// pictureFields are where a message has what the panel's picture was sent as.
var pictureFields = []string{"photo", "document"}

// ErrNoPicture: the message the panel sent a picture with has none in the answer, so there is
// nothing to know the picture by. The answer is not to be passed on.
var ErrNoPicture = errors.New("echo: no picture in the message the panel sent it with")

// MediaStore keeps the pictures: *db.Queries.
type MediaStore interface {
	SendPanelMedia(ctx context.Context, arg db.SendPanelMediaParams) (int64, error)
	DropPanelMediaSent(ctx context.Context, id int64) error
	RememberPanelMedia(ctx context.Context, arg db.RememberPanelMediaParams) error
	IsPanelMedia(ctx context.Context, fileSha256s []string) (bool, error)
}

// Media are the pictures with the QR code of a subscription's address the panel sent for the
// holder of the bot. Whoever has the id of one can send it to himself and read the address.
type Media struct {
	store MediaStore
	now   func() time.Time
}

// NewMedia keeps the pictures in store.
func NewMedia(store MediaStore, now func() time.Time) *Media { return &Media{store: store, now: now} }

// Sending notes that a call is about to put a picture of the subscription user into chat, before the
// call is made: without the note it is not. The answer may be lost with the picture sent, and the
// first update with it may come before Remember is done: while the note stands, every picture of the
// bot's that could be this one loses its ids. sent is for Remember or NotSent, one for each picture.
func (m *Media) Sending(ctx context.Context, chat, user int64) (sent int64, err error) {
	return m.store.SendPanelMedia(ctx, db.SendPanelMediaParams{ChatID: chat, UserID: user, CreatedAt: m.now().Unix()})
}

// NotSent takes the note back. Only Telegram's refusal of the call says so, or a call that never
// began; after a timeout or a broken connection the note stays.
func (m *Media) NotSent(ctx context.Context, sent int64) error {
	return m.store.DropPanelMediaSent(ctx, sent)
}

// Remember keeps the picture noted as sent by the message it is in, one Message of Telegram's
// answer as it came; of an album, call it with the message of the picture. It comes before
// Redactor.Answer, and after an error of it nothing of the answer is passed on: the note stays.
func (m *Media) Remember(ctx context.Context, sent int64, message []byte) error {
	doc, err := parse(message)
	if err != nil {
		return err
	}
	files := map[string]string{} // the hash of a file's id by its unique id: a statement takes each once
	for _, field := range pictureFields {
		if v := doc.get(field); v != nil {
			collectFiles(v, files)
		}
	}
	if len(files) == 0 {
		return ErrNoPicture
	}
	arg := db.RememberPanelMediaParams{Sent: sent, CreatedAt: m.now().Unix()}
	for unique, hash := range files {
		arg.UniqueIds, arg.FileHashes = append(arg.UniqueIds, unique), append(arg.FileHashes, hash)
	}
	return m.store.RememberPanelMedia(ctx, arg)
}

// collectFiles finds the sizes of a picture, or a file and its thumbnail.
func collectFiles(n *node, files map[string]string) {
	if id, unique := n.text(fieldFileID), n.text(fieldFileUnique); id != "" && unique != "" {
		files[unique] = secure.SHA256Hex(id)
	}
	for _, item := range n.items {
		collectFiles(item, files)
	}
}

// picture is a picture in a message of a bot's: the chat, and between which times it got there.
type picture struct {
	chat, since, until int64
	forwarded          bool
}

// lostSpan is how far, in seconds, the time of a note may be from that of its message: the call
// waits for its turn, and the clock of the panel is not Telegram's. Outside it other pictures of the
// bot's in the same chat keep their ids.
const lostSpan = int64(24 * time.Hour / time.Second)

// couldBe: the picture may be the one noted at the time at.
func (p picture) couldBe(at int64) bool { return p.since <= at+lostSpan && p.until >= at-lostSpan }

// pictureOf is the picture a message of a bot's has, or one that somebody forwarded from a bot. An
// edit may have put it into an older message; of a forwarded one Telegram does not tell the edits.
func pictureOf(message *node) (p picture, ok bool) {
	if !slices.ContainsFunc(pictureFields, func(field string) bool { return message.get(field) != nil }) {
		return picture{}, false
	}
	origin := message.get("forward_origin")
	forwarded := isBot(origin.get("sender_user"))
	if !forwarded && !sentByBot(message) {
		return picture{}, false
	}
	p.forwarded = forwarded
	p.chat, ok = message.get("chat").get("id").integer()
	p.until = timeOf(message, "date", math.MaxInt64)
	if forwarded {
		p.since = timeOf(origin, "date", 0)
	} else {
		p.since, p.until = timeOf(message, "date", 0), timeOf(message, "edit_date", p.until)
	}
	return p, ok
}

// timeOf is the time in the field name, without one otherwise.
func timeOf(n *node, name string, otherwise int64) int64 {
	if at, ok := n.get(name).integer(); ok {
		return at
	}
	return otherwise
}

// withoutIDs takes the ids off every file in n and marks it as a picture of the panel's.
func withoutIDs(n *node) {
	if n == nil {
		return
	}
	isID := func(name string) bool { return name == fieldFileID || name == fieldFileUnique }
	if slices.ContainsFunc(n.names, func(name *node) bool { return isID(name.str) }) {
		n.remove(isID)
		n.add(fieldMedia, newText(mediaSubQR))
	}
	for _, item := range n.items {
		withoutIDs(item)
	}
}

// Known: one of fileIDs is of a picture the panel sent. A call that names one is refused (§8.3).
func (m *Media) Known(ctx context.Context, fileIDs ...string) (bool, error) {
	hashes := make([]string, len(fileIDs))
	for i, id := range fileIDs {
		hashes[i] = secure.SHA256Hex(id)
	}
	return m.store.IsPanelMedia(ctx, hashes)
}
