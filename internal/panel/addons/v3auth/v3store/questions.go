package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// QuestionKind is what a question of the panel's to a subscriber is about.
type QuestionKind string

const (
	QuestionTransfer QuestionKind = "transfer"        // may the subscription go to another account
	QuestionUnlink   QuestionKind = "unlink"          // is the subscription to be taken off the account
	QuestionBalance  QuestionKind = "balance_invoice" // may the balance pay for the invoice
)

// Question is an open question of the panel's to a subscriber (§8.5).
type Question struct {
	ID int64
	// NonceSHA256 is the hex sha256 of the nonce its buttons carry.
	NonceSHA256 string
	Kind        QuestionKind
	// IID is the installation that asked for it; "": the panel did itself, as another account sent it
	// a code or the address of the subscription.
	IID string
	// User is the subscription, 0 only of a QuestionBalance. Chat is the account asked.
	User, Chat int64
	// To is the account a QuestionTransfer is to give the subscription to, 0 of any other.
	To int64
	// Message is the message with the buttons, 0 until Telegram took it.
	Message int64
	// Request is what else the kind keeps, a JSON object; nil: nothing.
	Request              json.RawMessage
	CreatedAt, ExpiresAt time.Time
}

func questionOf(row db.AddonQuestion, err error) (Question, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, v3auth.ErrNotFound
	}
	if err != nil {
		return Question{}, fmt.Errorf("v3store: read a question: %w", err)
	}
	return Question{ID: row.ID, NonceSHA256: row.NonceSha256, Kind: QuestionKind(row.Kind), IID: row.Iid.String, User: row.UserID.Int64, Chat: row.ChatID,
		To: row.ToTgID.Int64, Message: row.MessageID.Int64, Request: row.Request, CreatedAt: time.Unix(row.CreatedAt, 0), ExpiresAt: time.Unix(row.ExpiresAt, 0)}, nil
}

// OpenQuestion is the question that stands in the way of asked, over or not: one of its kind about its
// subscription, or to its account about the balance. v3auth.ErrNotFound: there is none.
func OpenQuestion(ctx context.Context, q *db.Queries, asked Question) (Question, error) {
	return questionOf(q.GetOpenAddonQuestion(ctx, db.GetOpenAddonQuestionParams{UserID: asked.User, Kind: string(asked.Kind), ChatID: asked.Chat}))
}

// QuestionOfNonce is the question whose buttons carry the nonce of that hash; v3auth.ErrNotFound:
// there is none, or none any more.
func QuestionOfNonce(ctx context.Context, q *db.Queries, nonceSHA256 string) (Question, error) {
	return questionOf(q.GetAddonQuestionByNonce(ctx, nonceSHA256))
}

// AddQuestion keeps a question and gives its id. false: there is one in its way already
// (OpenQuestion).
func AddQuestion(ctx context.Context, q *db.Queries, asked Question) (id int64, added bool, err error) {
	request := asked.Request
	if request == nil {
		request = json.RawMessage(`{}`)
	}
	id, err = q.AddAddonQuestion(ctx, db.AddAddonQuestionParams{NonceSha256: asked.NonceSHA256, Kind: string(asked.Kind),
		Iid: sql.NullString{String: asked.IID, Valid: asked.IID != ""}, UserID: nullID(asked.User), ChatID: asked.Chat, ToTgID: nullID(asked.To),
		Request: request, CreatedAt: asked.CreatedAt.Unix(), ExpiresAt: asked.ExpiresAt.Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("v3store: keep a question: %w", err)
	}
	return id, true, nil
}

// TakeQuestion deletes a question. false: it is gone already.
func TakeQuestion(ctx context.Context, q *db.Queries, id int64) (bool, error) {
	n, err := q.DeleteAddonQuestion(ctx, id)
	if err != nil {
		return false, fmt.Errorf("v3store: delete a question: %w", err)
	}
	return n > 0, nil
}

// LockAsker holds the installation iid and its grant until the transaction of q ends, while it may ask
// by scope. false: it may not now.
func LockAsker(ctx context.Context, q *db.Queries, iid, scope string) (bool, error) {
	_, err := q.LockAddonAsker(ctx, db.LockAddonAskerParams{Iid: iid, Scope: scope})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("v3store: the grant of %q: %w", iid, err)
	}
	return true, nil
}
