package echo_test

import (
	"context"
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
	for range 2 { // Telegram gives the same unique ids when the picture is sent again
		if err := media.Remember(ctx, 1042, []byte(photo)); err != nil {
			t.Fatal(err)
		}
	}
	if err := media.Remember(ctx, 1042, []byte(`{"text":"a","reply_to_message":`+photo+`}`)); err == nil {
		t.Error("a message without a picture is remembered")
	}
	r := echo.New(echo.Deps{Secrets: st.Q, Ledger: noLedger{}, LinkCode: func(string) bool { return false }})
	got, err := r.Answer(ctx, "iid", nil, []byte(`{"result":{"caption":"https://a.example/x/`+token+` https://b.example/sub/ivan","photo":[{"file_id":"other","file_unique_id":"u2"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"result":{"caption":"{{mikan:sub_link}} {{mikan:sub_link}}","photo":[{"mikan_media":"sub_qr"}]}}`; string(got) != want {
		t.Errorf("got %s\nwant %s", got, want)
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
