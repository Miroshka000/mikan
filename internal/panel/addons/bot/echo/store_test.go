package echo_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

type noLedger struct{}

func (noLedger) Known(context.Context, string, []echo.Message) (map[echo.Message]bool, error) {
	return nil, nil
}

// With the panel's own tables: a token and an imported one are found, a picture the panel sent
// is known by its unique id in an answer and by its id in a call, and goes with its user.
func TestWithTheDatabase(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	const token = "Ab3dEf6hIj9kLm2nOp5qRs8t"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec("INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (1042, 'a', $1, 0, 0, 0)", token)
	if _, err := st.Q.AddLegacySubToken(ctx, db.AddLegacySubTokenParams{Token: "ivan", UserID: 1042, Source: "3x-ui"}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO settings (key, value) VALUES ('legacy_sub_path', '"sub"')`)

	media := echo.NewMedia(st.Q, func() time.Time { return time.Unix(1, 0) })
	photo := `{"message_id":5,"photo":[{"file_id":"small","file_unique_id":"u1"},{"file_id":"large","file_unique_id":"u2"}]}`
	sending := func() int64 {
		t.Helper()
		sent, err := media.Sending(ctx, 7, 1042)
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	lost := sending()
	r := echo.New(echo.Deps{Secrets: st.Q, Ledger: noLedger{}, LinkCode: func(string) bool { return false }})
	pressed := `{"callback_query":{"message":{"chat":{"id":7},"date":2,"from":{"is_bot":true},"photo":[{"file_id":"small","file_unique_id":"u1"}]}}}`
	// The same picture, forwarded from the bot's chat into another one.
	passedOn := `{"message":{"chat":{"id":8},"date":3,"forward_origin":{"type":"user","sender_user":{"id":1,"is_bot":true},"date":2},"photo":[{"file_id":"small","file_unique_id":"u1"}]}}`
	mark := func(update string) string {
		return strings.Replace(update, `"file_id":"small","file_unique_id":"u1"`, `"mikan_media":"sub_qr"`, 1)
	}
	press := func(what, want string) {
		t.Helper()
		alsoWant := passedOn
		if want != pressed {
			alsoWant = mark(passedOn)
		}
		got, err := r.Updates(ctx, "iid", [][]byte{[]byte(pressed), []byte(passedOn)})
		if err != nil || string(got[0]) != want || string(got[1]) != alsoWant {
			t.Errorf("%s: %s (%v)\nwant %s and %s", what, got, err, want, alsoWant)
		}
		if got, err := r.Updates(ctx, "iid", [][]byte{[]byte(passedOn)}); err != nil || string(got[0]) != alsoWant {
			t.Errorf("%s, forwarded alone: %s (%v)\nwant %s", what, got, err, alsoWant)
		}
	}
	marked := mark(pressed)
	press("no answer yet", marked)
	if err := media.Remember(ctx, lost, []byte(`{"text":"a","reply_to_message":`+photo+`}`)); err == nil {
		t.Error("a message without a picture is remembered")
	}
	press("an answer without the picture", marked)
	if err := media.NotSent(ctx, lost); err != nil {
		t.Fatal(err)
	}
	press("not sent", pressed)
	for range 2 { // Telegram gives the same unique ids when the picture is sent again
		if err := media.Remember(ctx, sending(), []byte(photo)); err != nil {
			t.Fatal(err)
		}
	}
	press("remembered", marked)
	var notes int
	if err := st.DB.QueryRowContext(ctx, "SELECT count(*) FROM addon_panel_media_sent").Scan(&notes); err != nil || notes != 0 {
		t.Errorf("%d notes are left of pictures with an answer (%v)", notes, err)
	}
	got, err := r.Answer(ctx, "iid", nil, []byte(`{"result":{"caption":"https://a.example/x/`+token+` https://b.example/sub/ivan","photo":[{"file_id":"other","file_unique_id":"u2"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"result":{"caption":"{{mikan:sub_link}} {{mikan:sub_link}}","photo":[{"mikan_media":"sub_qr"}]}}`; string(got) != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	// "%00" is no text for PostgreSQL: it neither fails the batch nor takes the one beside it along.
	batch := [][]byte{[]byte(`{"text":"https://a.example/%00 a.example/%2500 a.example/%FF"}`), []byte(`{"text":"https://a.example/x/` + token + `x"}`)}
	if out, err := r.Updates(ctx, "iid", batch); err != nil || !bytes.Equal(out[0], batch[0]) || string(out[1]) != `{"text":"{{mikan:sub_link}}"}` {
		t.Errorf("%s (%v)", out, err)
	}
	known := func(fileID string) bool {
		t.Helper()
		ok, err := media.Known(ctx, fileID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !known("small") || !known("large") || known("other") {
		t.Error("the ids of the picture sent are known, and no others")
	}
	exec("DELETE FROM users WHERE id = 1042")
	if known("large") {
		t.Error("the picture outlived its subscription")
	}
}
