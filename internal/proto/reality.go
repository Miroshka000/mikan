package proto

// The keys of a template's reality-config that mikan reads.
const (
	realitySection      = "reality-config"
	realityDest         = "dest"
	realityPrivateKey   = "private-key"
	realityServerNames  = "server-names"
	realityShortIDs     = "short-id"
	realityRequireMLKEM = "require-x25519mlkem768"
	realityMaxTimeDiff  = "max-time-difference"
)

// RealityConfig is a template's reality-config, read one way for every reader of it: the
// keys mikan reads typed, every other key in Extra as it is, so that Section writes back
// what it read.
//
// A list (server-names, short-id) holds its values as the core reads them: strings, an empty
// one too, and whole numbers as their digits; one value alone is a list of one, and Section
// writes it as a list. A value of a form the core does not read (a list holding a map, a dest
// that is a number) stays in Extra, and its field is empty: the checks then refuse it.
type RealityConfig struct {
	Dest       string
	PrivateKey string
	// ServerNames are the names the clients may send, ShortIDs their short IDs; the core
	// takes a client that sends no short ID when one of them is empty.
	ServerNames []string
	ShortIDs    []string
	// RequireMLKEM: only clients that offer the post-quantum key exchange (X25519MLKEM768)
	// get in. A value other than true stays in Extra.
	RequireMLKEM bool
	Extra        map[string]any
}

// RealityOf reads t's reality-config; ok is false when t has none.
func RealityOf(t Template) (r RealityConfig, ok bool) {
	sec, ok := t[realitySection].(map[string]any)
	if !ok {
		return r, false
	}
	r.Extra = map[string]any{}
	for k, v := range sec {
		if !r.take(k, v) {
			r.Extra[k] = DeepCopy(v)
		}
	}
	return r, true
}

// take puts key k of value v in its field; false when k has none or v is of a form the field
// does not read.
func (r *RealityConfig) take(k string, v any) bool {
	var ok bool
	switch k {
	case realityDest:
		r.Dest, ok = v.(string)
	case realityPrivateKey:
		r.PrivateKey, ok = v.(string)
	case realityServerNames:
		r.ServerNames, ok = realityList(v)
	case realityShortIDs:
		r.ShortIDs, ok = realityList(v)
	case realityRequireMLKEM:
		r.RequireMLKEM = v == true
		ok = r.RequireMLKEM
	}
	return ok
}

// realityList reads a list of the section as the core reads it: its strings and whole
// numbers, one value alone as a list of one; false for anything else.
func realityList(v any) ([]string, bool) {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				if s = scalar(e); s == "" {
					return nil, false
				}
			}
			out = append(out, s)
		}
		return out, true
	case []string:
		return append([]string(nil), x...), true
	case string:
		if x == "" {
			return nil, true
		}
		return []string{x}, true
	}
	if s := scalar(v); s != "" {
		return []string{s}, true
	}
	return nil, false
}

// Section is r as a template's reality-config: the keys of Extra and the fields that are set.
func (r RealityConfig) Section() map[string]any {
	sec := make(map[string]any, len(r.Extra)+5)
	for k, v := range r.Extra {
		sec[k] = DeepCopy(v)
	}
	if r.Dest != "" {
		sec[realityDest] = r.Dest
	}
	if r.PrivateKey != "" {
		sec[realityPrivateKey] = r.PrivateKey
	}
	if len(r.ServerNames) > 0 {
		sec[realityServerNames] = toAnyList(r.ServerNames)
	}
	if len(r.ShortIDs) > 0 {
		sec[realityShortIDs] = toAnyList(r.ShortIDs)
	}
	if r.RequireMLKEM {
		sec[realityRequireMLKEM] = true
	}
	return sec
}

// Names are the server names that are not empty: the names a client of the panel may send.
func (r RealityConfig) Names() []string {
	return nonEmpty(r.ServerNames)
}

// ClientShortID is the short ID the panel's clients send: the first that is not empty.
func (r RealityConfig) ClientShortID() string {
	if ids := nonEmpty(r.ShortIDs); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func nonEmpty(list []string) []string {
	var out []string
	for _, s := range list {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
