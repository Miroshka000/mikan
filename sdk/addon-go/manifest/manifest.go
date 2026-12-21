package manifest

import (
	"encoding/json"
	"fmt"
)

// Manifest is a mikan.addon.json of protocol 3 (§3). The types of this package mirror
// manifest.schema.json: json.Marshal of a Manifest gives a manifest Parse reads the same, less
// the contributions it did not know. Parse fills in what a field left out means, so nobody who
// reads a Manifest repeats a default.
type Manifest struct {
	Protocol    int    `json:"manifest"`
	Ref         string `json:"ref"` // <ns>/<name>
	Version     string `json:"version"`
	Name        Text   `json:"name"`
	Description Text   `json:"description"`
	Homepage    string `json:"homepage,omitempty"`
	// Source is where the build comes from; the consent window shows it for community addons.
	Source *Source `json:"source,omitempty"`
	// Publisher is nil in an unsigned manifest alone, whose Ref is local/<name> (§2.5).
	Publisher *Publisher `json:"publisher,omitempty"`
	// Requires is engines; Engines reads its version of the addon API.
	Requires    Requires          `json:"engines"`
	Runtime     Runtime           `json:"runtime"`
	Contacts    Contacts          `json:"contacts,omitzero"`
	Permissions []Permission      `json:"permissions,omitempty"`
	Egress      []EgressRule      `json:"egress,omitempty"`
	Secrets     map[string]Secret `json:"secrets,omitempty"`
	// Settings is nil when the addon has no form.
	Settings    *Settings   `json:"settings,omitempty"`
	Contributes Contributes `json:"contributes,omitzero"`
}

// Text is a text for people by language, such as {"ru": …, "en": …}. It comes from the author
// as it is: whoever shows it takes it for plain text and drops control and bidi characters.
type Text map[string]string

// Source is the repository and the commit of a build.
type Source struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
}

// Publisher is the namespace of Ref and the key that signed the manifest, which
// addontrust.ParsePublisherKey takes.
type Publisher struct {
	NS  string `json:"ns"`
	Key string `json:"key"`
}

// Requires is what the addon cannot run without.
type Requires struct {
	// AddonAPI is a range of the addon API such as ">=3.0 <4".
	AddonAPI string `json:"addon-api"`
	// Features are capabilities of the panel (§12.2): one without them refuses the install.
	Features []string `json:"features,omitempty"`
}

// The kinds of Runtime.Type (§11).
const (
	RuntimeContainer = "container"
	RuntimeExternal  = "external"
	RuntimeWASM      = "wasm"
)

// Runtime is how the addon runs. Image, Digest and CPUs are a container's, Module is wasm's.
type Runtime struct {
	Type   string  `json:"type"`
	Image  string  `json:"image,omitempty"`
	Digest string  `json:"digest,omitempty"`
	Module string  `json:"module,omitempty"`
	MemMB  int     `json:"mem_mb,omitempty"`
	CPUs   float64 `json:"cpus,omitempty"`
}

// Contacts is how long an account that turned to the addon stays its contact (§4.1).
type Contacts struct {
	WindowDays int  `json:"window_days"`
	Why        Text `json:"why,omitempty"`
}

// Permission is a scope the addon asks (§4.1). An empty Objects is the scope's own default.
type Permission struct {
	Scope    string           `json:"scope"`
	Objects  string           `json:"objects,omitempty"`
	Refs     []string         `json:"refs,omitempty"`
	Fields   []string         `json:"fields,omitempty"`
	Limits   map[string]Limit `json:"limits,omitempty"`
	Optional bool             `json:"optional,omitempty"`
	Why      Text             `json:"why,omitempty"`
}

// Limit is the ceiling the addon asks for a budget (§4.6): a size as the author wrote it, such
// as 1.5GiB, or with an empty Size a number.
type Limit struct {
	N    int64
	Size string
}

func (l Limit) MarshalJSON() ([]byte, error) {
	if l.Size != "" {
		return json.Marshal(l.Size)
	}
	return json.Marshal(l.N)
}

func (l *Limit) UnmarshalJSON(b []byte) error {
	*l = Limit{}
	if isJSONString(b) {
		return json.Unmarshal(b, &l.Size)
	}
	return json.Unmarshal(b, &l.N)
}

// isJSONString tells the string form of a value that has another one too.
func isJSONString(b []byte) bool { return len(b) > 0 && b[0] == '"' }

// EgressRule is a host the addon may go to and its ports, TLS on each (§10.4). Host may start
// with "*.", which the panel takes from the addons of some tiers only.
type EgressRule struct {
	Host  string `json:"host"`
	Ports []int  `json:"ports,omitempty"`
}

// Engines reads engines.addon-api and gives the oldest version of the addon API the addon
// runs on, such as 3.1: as 3.x only adds, any panel of that version or a later one of 3.x takes
// the manifest (§14.2). Parse has checked the range of the manifest it gave.
func (m *Manifest) Engines() (string, error) {
	minor, err := oldestMinor(m.Requires.AddonAPI)
	if err != nil {
		return "", invalid(pointerAddonAPI, err.Error())
	}
	return apiVersion(minor), nil
}

// apiVersion is a version of the addon API by its minor.
func apiVersion(minor int) string { return fmt.Sprintf("%d.%d", protocol, minor) }
