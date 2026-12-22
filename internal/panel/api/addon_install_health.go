package api

import (
	"cmp"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
)

// How an installation of addons v3 does, for its card: what the panel knows of its process (spec §12.4),
// and how the host's last start of it went (§11.5).

// AddonOutcomeView is how the last build the host was asked to run went.
type AddonOutcomeView struct {
	State   string     `json:"state" enum:"done,failed,refused" doc:"done — новая сборка прошла рукопожатие; failed — не запустилась, сервер вернул прежнюю или остановил аддон; refused — сервер отказался её запускать"`
	Version string     `json:"version,omitempty" doc:"Версия этой сборки; нет — её прав у установки уже нет"`
	Code    string     `json:"code,omitempty"`
	Text    AddonWords `json:"text" doc:"Что значит code"`
	Error   string     `json:"error,omitempty" doc:"Строка сервера о сбое"`
}

// outcomeErrorMax bounds the host's own line of what went wrong.
const outcomeErrorMax = 500

// addonOutcome is what the host tells of the last build it was asked to run of the installation, nil
// for nothing.
func (h *handlers) addonOutcome(card v3store.InstallCard) *AddonOutcomeView {
	if h.d.AddonInstalls.Last == nil {
		return nil
	}
	last, ok := h.d.AddonInstalls.Last(card.Install.IID)
	if !ok {
		return nil
	}
	text := cmp.Or(v3host.CodeTexts[last.Code], spec.Errors[last.Code].Text)
	v := &AddonOutcomeView{State: string(last.State), Code: last.Code, Text: AddonWords{Ru: text.Ru, En: text.En}, Error: spec.CleanLine(last.Error, outcomeErrorMax)}
	switch inst := card.Install; {
	case inst.Grant != nil && inst.Grant.ManifestSHA256 == last.ManifestSHA256:
		v.Version = card.Current.Version
	case inst.Next != nil && inst.Next.ManifestSHA256 == last.ManifestSHA256:
		v.Version = card.Next.Version
	}
	return v
}

// AddonHealthView is what the panel knows of the process of an addon (§12.4).
type AddonHealthView struct {
	SessionAt   *time.Time          `json:"session_at,omitempty" doc:"Последнее рукопожатие: аддон повторяет его каждые 10–15 минут"`
	SDK         string              `json:"sdk,omitempty" doc:"На чём написан, по слову аддона"`
	Features    []string            `json:"features" doc:"Общие возможности панели и аддона"`
	Lanes       []AddonLaneView     `json:"lanes" doc:"Полосы очереди, в которых аддона ждут"`
	UnreadSince *time.Time          `json:"unread_since,omitempty" doc:"С какого времени аддон не прочитал события"`
	Report      *AddonReportView    `json:"report,omitempty" doc:"Что аддон сообщил о себе сам"`
	Check       *AddonCheckView     `json:"check,omitempty" doc:"Итог последней проверки настроек"`
	Refusal     *AddonRefusalView   `json:"refusal,omitempty" doc:"Последний отказ в рукопожатии"`
	Migration   *AddonMigrationView `json:"migration,omitempty" doc:"Перенос данных аддона после обновления, пока он не закончен"`
}

// AddonLaneView is a lane of the inbox somebody waits in for the addon.
type AddonLaneView struct {
	Lane  string `json:"lane"`
	Works bool   `json:"works" doc:"Аддон забирает из неё работу"`
}

// AddonReportView is the last word of an addon on itself.
type AddonReportView struct {
	Status  string     `json:"status" enum:"ok,degraded"`
	Code    string     `json:"code,omitempty"`
	Message AddonWords `json:"message"`
	At      time.Time  `json:"at"`
}

// AddonCheckView is the outcome of the last check of an addon's settings.
type AddonCheckView struct {
	Status   string             `json:"status" enum:"ok,warn,fail"`
	Problems []AddonProblemView `json:"problems"`
	At       time.Time          `json:"at"`
}

// AddonProblemView is what an addon says of a field of its settings.
type AddonProblemView struct {
	Field   string     `json:"field,omitempty" doc:"Поле настроек; нет — о форме целиком"`
	Code    string     `json:"code"`
	Message AddonWords `json:"message"`
}

// AddonRefusalView is the last refusal of a handshake.
type AddonRefusalView struct {
	Code string     `json:"code"`
	Text AddonWords `json:"text"`
	At   time.Time  `json:"at"`
}

// AddonMigrationView is a move of an addon's data that is not over.
type AddonMigrationView struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Failures int    `json:"failures"`
	Code     string `json:"code,omitempty" doc:"Код последнего сбоя: свой у аддона или addon_timeout"`
	Failed   bool   `json:"failed" doc:"true — аддон больше не пробует, до следующего обновления"`
}

func healthView(health inbox.Health) *AddonHealthView {
	v := &AddonHealthView{SessionAt: timeOrNil(health.Session.At), SDK: health.Session.SDK, Features: append([]string{}, health.Session.Features...),
		Lanes: make([]AddonLaneView, 0, len(health.Lanes)), UnreadSince: timeOrNil(health.UnreadSince)}
	for _, lane := range health.Lanes {
		v.Lanes = append(v.Lanes, AddonLaneView(lane))
	}
	if r := health.Report; r.Status != "" {
		v.Report = &AddonReportView{Status: string(r.Status), Code: r.Code, Message: addonWords(manifest.Text(r.Message)), At: r.At.UTC()}
	}
	if c := health.Check; c.Status != "" {
		v.Check = &AddonCheckView{Status: string(c.Status), Problems: make([]AddonProblemView, 0, len(c.Problems)), At: c.At.UTC()}
		for _, p := range c.Problems {
			v.Check.Problems = append(v.Check.Problems, AddonProblemView{Field: p.Field, Code: p.Code, Message: addonWords(manifest.Text(p.Message))})
		}
	}
	if r := health.Refusal; r.Code != "" {
		text := spec.Errors[r.Code].Text
		v.Refusal = &AddonRefusalView{Code: r.Code, Text: AddonWords{Ru: text.Ru, En: text.En}, At: r.At.UTC()}
	}
	if m := health.Migration; m.From != "" {
		v.Migration = &AddonMigrationView{From: m.From, To: m.To, Failures: m.Failures, Code: m.Code, Failed: m.Failed()}
	}
	return v
}
