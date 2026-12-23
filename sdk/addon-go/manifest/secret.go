package manifest

import "encoding/json"

// How a secret reaches the addon (Secret.Delivery, §9.3).
const (
	// DeliveryRef lets the addon only name the secret: the panel puts it into a request.
	DeliveryRef = "ref"
	// DeliveryValue gives the addon the value.
	DeliveryValue = "value"
)

// Secret is a value the admin enters and the panel keeps (§9.3).
type Secret struct {
	Title       Text `json:"title"`
	Description Text `json:"description,omitempty"`
	// Hosts are where the panel may send it, each a host or a settings field with x-mikan-egress.
	Hosts    []Value `json:"hosts,omitempty"`
	Inject   *Inject `json:"inject,omitempty"`
	Delivery string  `json:"delivery,omitempty"`
	OAuth2   *OAuth2 `json:"oauth2,omitempty"`
}

// Value is a constant the manifest writes, or the settings field the admin enters it in
// (settingRef); a Setting is a field of the form itself, not of an object inside it.
type Value struct {
	Const   string
	Setting string
}

// settingRef is a Value of a settings field as the manifest writes it.
type settingRef struct {
	Setting string `json:"setting"`
}

func (v Value) MarshalJSON() ([]byte, error) {
	if v.Setting != "" {
		return json.Marshal(settingRef{v.Setting})
	}
	return json.Marshal(v.Const)
}

func (v *Value) UnmarshalJSON(b []byte) error {
	*v = Value{}
	if isJSONString(b) {
		return json.Unmarshal(b, &v.Const)
	}
	var ref settingRef
	err := json.Unmarshal(b, &ref)
	v.Setting = ref.Setting
	return err
}

// Inject is where the panel puts a secret into a request: exactly one of its fields is set,
// and Format goes with Header.
type Inject struct {
	Header string `json:"header,omitempty"`
	Format string `json:"format,omitempty"` // of the header's value, {} where the secret goes
	Query  string `json:"query,omitempty"`
	Body   string `json:"body,omitempty"` // JSON pointer into the body
	Basic  *Basic `json:"basic,omitempty"`
	Path   string `json:"path,omitempty"` // {} where the secret goes
	Form   string `json:"form,omitempty"`
	URL    bool   `json:"url,omitempty"` // the secret is the whole address
	SigV4  *SigV4 `json:"sigv4,omitempty"`
}

// Basic is HTTP basic authentication with the secret for the password.
type Basic struct {
	User Value `json:"user"`
}

// SigV4 signs a request as AWS does, with the secret for the secret access key.
type SigV4 struct {
	Service string `json:"service"`
	Region  Value  `json:"region"`
	KeyID   Value  `json:"key_id"`
}

// OAuth2 is a secret the panel gets by the admin's login and refreshes itself.
type OAuth2 struct {
	AuthorizeURL string   `json:"authorize_url"`
	TokenURL     string   `json:"token_url"`
	Scopes       []string `json:"scopes,omitempty"`
}
