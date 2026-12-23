package session

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// State is what the last handshake said of the installation. It is never changed in place.
type State struct {
	AddonAPI     string // the newest minor both sides speak
	Addon        Addon
	Features     []string
	Grant        Grant
	Limits       transport.Limits
	Lanes        []string
	MaxWait      time.Duration // of a poll
	WantsBundle  bool          // the panel asks for the bundle of the pages
	Deprecations []Deprecation
}

// Addon is the installation as the panel knows it.
type Addon struct {
	IID     string `json:"iid"`
	Ref     string `json:"ref"`
	Version string `json:"version"`
	Epoch   int64  `json:"epoch"`
}

// Grant is what the admin approved.
type Grant struct {
	Rev      int64   `json:"rev"`
	State    string  `json:"state"`
	Scopes   []Scope `json:"scopes"`
	Contacts struct {
		WindowDays int `json:"window_days"`
	} `json:"contacts"`
	DeniedOptional []string   `json:"denied_optional"`
	Inactive       []Inactive `json:"inactive"`
}

// Scope is one approved scope with the admin's choice for it.
type Scope struct {
	Scope   string                     `json:"scope"`
	Objects string                     `json:"objects"`
	Fields  []string                   `json:"fields"`
	Limits  map[string]int64           `json:"limits"`
	Lists   map[string][]int64         `json:"lists"`
	Ranges  map[string]json.RawMessage `json:"ranges"`
}

// Inactive is a contribution or a scope the panel took and did not turn on.
type Inactive struct {
	Point  string `json:"point"`
	Scope  string `json:"scope"`
	Reason string `json:"reason"`
}

// Deprecation is something the addon uses that goes after Sunset.
type Deprecation struct {
	What   string `json:"what"`
	Sunset string `json:"sunset"`
}

// Grants tells whether scope is approved and on.
func (s *State) Grants(scope string) bool {
	return slices.ContainsFunc(s.Grant.Scopes, func(g Scope) bool { return g.Scope == scope }) &&
		!slices.ContainsFunc(s.Grant.Inactive, func(i Inactive) bool { return i.Scope == scope })
}

// ByEvent tells whether scope is approved with the selector event alone.
func (s *State) ByEvent(scope string) bool {
	return slices.ContainsFunc(s.Grant.Scopes, func(g Scope) bool { return g.Scope == scope && g.Objects == string(addonauth.SelectorEvent) })
}

// Speaks tells whether the panel has what came with the minor since; "" is what 3.0 has.
func (s *State) Speaks(since string) bool {
	if since == "" {
		return true
	}
	major, minor, ok := versionOf(since)
	haveMajor, haveMinor, known := versionOf(s.AddonAPI)
	return ok && known && major == haveMajor && minor <= haveMinor
}

func versionOf(v string) (major, minor int, ok bool) {
	a, b, found := strings.Cut(v, ".")
	major, errMajor := strconv.Atoi(a)
	minor, errMinor := strconv.Atoi(b)
	return major, minor, found && errMajor == nil && errMinor == nil
}

// PollWait is how long a poll asks to wait.
func (s *State) PollWait() time.Duration {
	longest := contract.PollWaitMaxMS * time.Millisecond
	if s.MaxWait <= 0 || s.MaxWait > longest {
		return longest
	}
	return s.MaxWait
}
