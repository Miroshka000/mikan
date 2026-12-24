package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3migrate"
)

// The panel that has something of v2 in its database asks the host for a plan and holds want.json and the
// installations back; it carries the plan out as it comes, and then want.json is there before the mark
// (§16.5).
func TestPanelMovesTheAddonsByThePlanOfTheHost(t *testing.T) {
	a := newHostedAddon(t, true)
	if _, err := a.st.DB.Exec(`INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('shop', '2.0.0', '["bot"]', 1)`); err != nil {
		t.Fatal(err)
	}
	a.restart()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	// marked waits for the panel to write the mark of state.
	marked := func(state v3migrate.State) (s v3migrate.Status) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			b, err := os.ReadFile(filepath.Join(a.dir, filepath.FromSlash(v3migrate.StatusFile)))
			if err == nil {
				err = json.Unmarshal(b, &s)
			}
			if err == nil && s.State == state {
				return s
			}
		}
		t.Fatalf("the mark is not %s but %+v", state, s)
		return s
	}
	wantFile := filepath.Join(a.dir, filepath.FromSlash(v3host.WantFile))
	marked(v3migrate.StateNeedPlan)
	if _, err := os.Stat(wantFile); !errors.Is(err, fs.ErrNotExist) || !a.p.addonsMoving() {
		t.Errorf("want.json before the move: %v, moving %t", err, a.p.addonsMoving())
	}

	a.says(v3migrate.PlanFile, `{"format": 1, "id": "0123456789abcdef0123456789abcdef", "at": 1, "release": "3.0.0", "basis": "request", "ack": "none", "holder": "keep",
		"host_features": ["addons-v3"], "adopt": [], "install": [], "stop": []}`)
	mark := marked(v3migrate.StateDone)
	if mark.Installs["shop"].Outcome != v3migrate.OutcomeStopped || len(mark.Installs) != 1 {
		t.Errorf("the mark is %+v", mark)
	}
	var want v3host.Want
	b, err := os.ReadFile(wantFile)
	if err == nil {
		err = json.Unmarshal(b, &want)
	}
	if _, runs := want.Installs["own-bot"]; err != nil || !runs || want.Gen < mark.WantGen || mark.WantGen == 0 {
		t.Errorf("want.json is %+v with the mark of gen %d: %v", want, mark.WantGen, err)
	}
	if a.p.addonsMoving() {
		t.Error("the move is still pending")
	}
}

func TestAddonMoveText(t *testing.T) {
	all := v3migrate.Told{Moved: []string{"cryptobot", "telegram"}, Waiting: []string{"mine"}, Stopped: []string{"shop"},
		Failed: map[string]string{"tribute": v3migrate.CodeSecretNotDeclared, "odd": "moon<phase>"}, Keys: 2}
	for _, c := range []struct {
		name, lang string
		told       v3migrate.Told
		want       string
	}{
		{"all there may be", "ru", all, "🔄 <b>Панель перевела аддоны на v3</b>\n" +
			"Перешли с правами, настройками и данными: cryptobot, telegram.\n" +
			"Ждут вашего согласия на права, до этого не работают: mine. Окно согласия открывается на странице аддона.\n" +
			"Остановлены: shop. Данные целы, для работы нужны версии v3.\n" +
			"Не перешли, данные целы:\n• odd: moon&lt;phase&gt;\n• tribute: Версия v3 не объявляет секретом ключ провайдера, который был в прежней\nПанель попробует снова сама.\n" +
			"В данных аддонов найдены действующие ключи API панели: 2. Отзовите их или оставьте в итоге обновления, в настройках панели."},
		{"what went over alone", "en", v3migrate.Told{Moved: []string{"telegram"}}, "🔄 <b>The panel has moved the addons to v3</b>\n" +
			"Moved with their permissions, settings and data: telegram."},
	} {
		if got := addonMoveText(c.lang, c.told); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}
