package echo

import (
	"context"
	"errors"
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

// ErrNoPicture: the message the panel sent a picture with has none in the answer, so there is
// nothing to know the picture by. The answer is not to be passed on.
var ErrNoPicture = errors.New("echo: no picture in the message the panel sent it with")

// MediaStore keeps the pictures: *db.Queries.
type MediaStore interface {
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

// Remember keeps the picture of the subscription user that message, one Message of Telegram's
// answer as it came, was sent with; of an album, call it with the message of the picture.
// Without it Redactor.Answer lets the picture through: it comes before, and after an error of it
// nothing of the answer is passed on.
func (m *Media) Remember(ctx context.Context, user int64, message []byte) error {
	doc, err := parse(message)
	if err != nil {
		return err
	}
	files := map[string]string{} // the hash of a file's id by its unique id: a statement takes each once
	for _, field := range []string{"photo", "document"} {
		if v := doc.get(field); v != nil {
			collectFiles(v, files)
		}
	}
	if len(files) == 0 {
		return ErrNoPicture
	}
	arg := db.RememberPanelMediaParams{UserID: user, CreatedAt: m.now().Unix()}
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

// Known: one of fileIDs is of a picture the panel sent. A call that names one is refused (§8.3).
func (m *Media) Known(ctx context.Context, fileIDs ...string) (bool, error) {
	hashes := make([]string, len(fileIDs))
	for i, id := range fileIDs {
		hashes[i] = secure.SHA256Hex(id)
	}
	return m.store.IsPanelMedia(ctx, hashes)
}
