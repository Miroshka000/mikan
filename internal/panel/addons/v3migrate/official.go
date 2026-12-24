package v3migrate

import "slices"

// Official is an addon of protocol 1 or 2 that mikan builds, by its entry in the host's state.
type Official struct {
	// ID is the iid of its installation in v3 as well.
	ID string
	// Image is without a tag or the digest.
	Image    string
	Protocol int
	// Secrets are the keys of its v1 settings that hold a secret of the provider.
	Secrets []string
}

// officials are the seven. A test holds them to testdata/addons-v3/migrate/official-v2.json, the one
// table for the panel and the host.
var officials = []Official{
	{ID: "cardlink", Image: "ghcr.io/getmikan/adapter-cardlink", Protocol: 1, Secrets: []string{"api_token"}},
	{ID: "cryptobot", Image: "ghcr.io/getmikan/adapter-cryptobot", Protocol: 1, Secrets: []string{"token"}},
	{ID: "platega", Image: "ghcr.io/getmikan/adapter-platega", Protocol: 1, Secrets: []string{"secret"}},
	{ID: "rollypay", Image: "ghcr.io/getmikan/adapter-rollypay", Protocol: 1, Secrets: []string{"api_key", "signing_secret"}},
	{ID: "tribute", Image: "ghcr.io/getmikan/adapter-tribute", Protocol: 1, Secrets: []string{"api_key"}},
	{ID: "yookassa", Image: "ghcr.io/getmikan/adapter-yookassa", Protocol: 1, Secrets: []string{"secret_key"}},
	{ID: "telegram", Image: "ghcr.io/getmikan/tool-telegram", Protocol: 2},
}

// OfficialOf is the official addon an entry of the host's state is (§16.5, step 2): it comes from the
// catalog, whose source is empty, and its id, image and protocol are those of one line of the table.
// Any other is not mikan's code, whatever id it runs under: the admin may have put his own image
// under an id that became official later.
func OfficialOf(id, source, image string, protocol int) (Official, bool) {
	if protocol == 0 {
		protocol = 1 // an entry from before protocol 2 names none
	}
	i := slices.IndexFunc(officials, func(o Official) bool { return o.ID == id && o.Image == image && o.Protocol == protocol })
	if i < 0 || source != "" {
		return Official{}, false
	}
	return officials[i], true
}

// officialAdapter is the payment adapter of v1 that mikan built under id.
func officialAdapter(id string) (Official, bool) {
	i := slices.IndexFunc(officials, func(o Official) bool { return o.ID == id && len(o.Secrets) > 0 })
	if i < 0 {
		return Official{}, false
	}
	return officials[i], true
}
