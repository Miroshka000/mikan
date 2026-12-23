package layer

import (
	"context"
	"encoding/json"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

var getSettings = Operation("get-addon-settings")

// SavedSettings are the values of the addon's form as the admin saved them. A field he left empty
// is not among them.
type SavedSettings struct {
	Values  map[string]json.RawMessage `json:"values"`
	Secrets map[string]struct {
		Set bool `json:"set"`
	} `json:"secrets"`
}

// LoadSettings reads them from the panel.
func LoadSettings(ctx context.Context, c *api.Client) (*SavedSettings, error) {
	saved := &SavedSettings{}
	if err := c.Do(ctx, getSettings, api.Request{}, saved); err != nil {
		return nil, err
	}
	return saved, nil
}
