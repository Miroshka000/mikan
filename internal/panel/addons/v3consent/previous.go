package v3consent

import (
	"slices"

	"mikan/internal/panel/addons/spec"
)

// Previous is an installation whose data the version may get in its place (§2.6, §16.7): an addon of v1 or
// v2 that stopped, the same addon under another key of its publisher, or the pair's own one that was
// removed and keeps its data still.
type Previous struct {
	IID, Ref, Version string
	Protocol          int
	Removed           bool
	// Proof is what the data go to the version by, ProofNone with a Reason for data that do not.
	Proof  Proof
	Reason PreviousReason
	// Decide: the version is of the pair the installation has, and there is one installation of a pair. So
	// the admin says what becomes of its data before anything is installed.
	Decide bool
	// Rights are what he approved in v2, beside what stands in their place.
	Rights []PreviousRight
	// KVBytes and GrantKeys are how much is kept. A window alone needs them.
	KVBytes, GrantKeys int64
}

// PreviousRight is a right of protocol 2 (v3migrate.Explain). It explains and gives nothing.
type PreviousRight struct {
	Right string
	// Was is what it let the addon do, and Changes what is different in v3; empty for nothing to tell.
	Was, Changes spec.Text
	// Scopes are those in its place.
	Scopes []string
}

// Proof is what shows that the data of an installation are those of the publisher of a version.
type Proof string

const (
	// ProofPublisherKey: the key that signed the version is the one they are kept for (§9.4).
	ProofPublisherKey Proof = "publisher_key"
	// ProofRegistry: the registry has both of one repository of one owner by their numbers on GitHub, as a
	// name is free for anybody once its owner has renamed the repository.
	ProofRegistry Proof = "registry"
	// ProofSourceKey: the source signs with the key it was pinned to in v2, and lists both by one name.
	ProofSourceKey Proof = "source_key"
	// ProofCatalog: both are mikan's own, of one name in its catalog, which told no key of a publisher before v3.
	ProofCatalog Proof = "catalog"
	// ProofAdmin: there is the admin's word alone.
	ProofAdmin Proof = "admin"
	ProofNone  Proof = "none"
)

// PreviousReason is why the data of an installation do not go to the version.
type PreviousReason string

const (
	// ReasonRepoUnknown and ReasonOwnerUnknown: the registry does not tell the number, or the panel could not
	// read it.
	ReasonRepoUnknown  PreviousReason = "repo_unknown"
	ReasonOwnerUnknown PreviousReason = "owner_unknown"
	ReasonRepoOther    PreviousReason = "repo_other"
	ReasonOwnerOther   PreviousReason = "owner_other"
	// ReasonSourceUnsigned: the source had no key in v2, and ReasonSourceKeyOther: it has another one now.
	ReasonSourceUnsigned PreviousReason = "source_unsigned"
	ReasonSourceKeyOther PreviousReason = "source_key_other"
	// ReasonOriginOther: the installation is from another place than the version.
	ReasonOriginOther PreviousReason = "origin_other"
	// ReasonUnproven: both are of the catalog, and the version is by a key the addon is not known to have.
	ReasonUnproven PreviousReason = "unproven"
)

// ConsentPrevious is an installation of before whose data the version may get.
type ConsentPrevious struct {
	IID       string         `json:"iid" doc:"С ним идёт transfer_data"`
	Ref       string         `json:"ref"`
	Protocol  int            `json:"protocol" doc:"1 и 2 — аддон остановлен, его протокол удалён; 3 — тот же аддон, чью версию подписал другой ключ издателя"`
	Version   string         `json:"version,omitempty" doc:"Версия, от которой остались данные"`
	Removed   bool           `json:"removed,omitempty" doc:"Аддон удалён, данные ещё хранятся"`
	KVBytes   int64          `json:"kv_bytes" doc:"Сколько занимает хранилище (KV)"`
	GrantKeys int64          `json:"grant_keys" doc:"Сколько хранится ключей выдач дней и трафика"`
	Proof     string         `json:"proof" enum:"publisher_key,registry,source_key,catalog,admin,none" doc:"Чем доказано, что данные того же автора: ключом издателя, номерами репозитория и владельца в реестре, ключом источника; catalog — оба аддона из каталога mikan; admin — решает только админ; none — передать нельзя"`
	Reason    string         `json:"reason,omitempty" enum:"repo_unknown,owner_unknown,repo_other,owner_other,source_unsigned,source_key_other,origin_other,unproven" doc:"Почему передать нельзя"`
	Decide    bool           `json:"decide" doc:"Без решения не установить: нужен transfer_data или discard_data"`
	Rights    []ConsentRight `json:"rights" doc:"Права, которые были у аддона v2. Только справка: права версии v3 — в scopes"`
}

// ConsentRight is a right of v2 beside what stands in its place.
type ConsentRight struct {
	Right   string   `json:"right" doc:"Имя права в v2"`
	Was     string   `json:"was,omitempty" doc:"Что оно давало"`
	Scopes  []string `json:"scopes" doc:"Области v3 на его месте"`
	Changes string   `json:"changes,omitempty" doc:"Что изменилось"`
}

func (o *offer) previous(lang spec.Lang) []ConsentPrevious {
	out := make([]ConsentPrevious, len(o.in.Previous))
	for i, p := range o.in.Previous {
		out[i] = ConsentPrevious{IID: p.IID, Ref: p.Ref, Protocol: p.Protocol, Version: p.Version, Removed: p.Removed, KVBytes: p.KVBytes,
			GrantKeys: p.GrantKeys, Proof: string(p.Proof), Reason: string(p.Reason), Decide: p.Decide, Rights: make([]ConsentRight, len(p.Rights))}
		for j, r := range p.Rights {
			out[i].Rights[j] = ConsentRight{Right: r.Right, Was: r.Was.In(lang), Scopes: append([]string{}, r.Scopes...), Changes: r.Changes.In(lang)}
		}
	}
	return out
}

// previousForm is what the hash of a window has of a Previous: whose data they are and by what they go, as
// the admin's decision on them is of that. How much there is changes while an addon runs.
type previousForm struct {
	IID, Ref, Version string
	Protocol          int
	Removed, Decide   bool
	Proof             Proof
	Reason            PreviousReason
	Rights            []string
}

func previousForms(previous []Previous) []previousForm {
	var out []previousForm
	for _, p := range previous {
		f := previousForm{IID: p.IID, Ref: p.Ref, Version: p.Version, Protocol: p.Protocol, Removed: p.Removed, Decide: p.Decide, Proof: p.Proof, Reason: p.Reason}
		for _, r := range p.Rights {
			f.Rights = append(f.Rights, r.Right)
		}
		slices.Sort(f.Rights)
		out = append(out, f)
	}
	return out
}
