package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// AddonSuccessorView is the version of v3 of an addon of v1 or v2 that stopped (spec §16.8).
type AddonSuccessorView struct {
	State    string `json:"state" enum:"available,none,unknown,own" doc:"available — версия v3 есть; none — пока нет; unknown — сейчас не узнать: каталог, реестр или источник не прочитан либо репозиторий аддона неизвестен; own — свой аддон, его версию собирает сам админ"`
	Kind     string `json:"kind,omitempty" enum:"catalog,registry,source" doc:"Откуда ставить версию"`
	SourceID int64  `json:"source_id,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Version  string `json:"version,omitempty"`
	Proof    string `json:"proof,omitempty" enum:"publisher_key,registry,source_key,catalog,admin,none" doc:"Чем доказано, что данные того же автора; none — к этой версии они не перейдут"`
	Reason   string `json:"reason,omitempty" enum:"repo_unknown,owner_unknown,repo_other,owner_other,source_unsigned,source_key_other,origin_other,unproven" doc:"Почему данные не перейдут"`
}

type addonSuccessorOutput struct{ Body AddonSuccessorView }

func (h *handlers) registerAddonSuccessor() {
	op := sessionOps(tagAddonsV3)("get-addon-successor", http.MethodGet, addonInstallPath+"/successor", "Есть ли версия v3 у остановленного аддона", 0)
	op.Description = "Только для аддонов прежних протоколов, которые остановило обновление панели; для любой другой установки — 404. " +
		"Версия реестра ищется по номеру репозитория на GitHub, а не по его имени. Перейдут ли данные, окончательно решает установка."
	huma.Register(h.api, op, h.getAddonSuccessor)
}

func (h *handlers) getAddonSuccessor(ctx context.Context, in *addonInstallInput) (*addonSuccessorOutput, error) {
	if err := h.addonsV3Here(); err != nil {
		return nil, err
	}
	s, err := h.d.AddonSuccessors.Of(ctx, in.IID)
	if err != nil {
		return nil, answerRefusal(err)
	}
	view := AddonSuccessorView{State: string(s.State), Ref: s.Ref, Version: s.Version, Proof: string(s.Proof), Reason: string(s.Reason)}
	if s.Kind != v3auth.SourceLocal {
		view.Kind, view.SourceID = string(s.Kind), s.SourceID
	}
	return &addonSuccessorOutput{Body: view}, nil
}
