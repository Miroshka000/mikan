package cli

import (
	"context"
	"encoding/json"
	"io"

	"mikan/internal/panel/settings"
)

// portsCmd is `admin ports`: the ports the panel listens on, as JSON for the installer. When
// the panel's own node leaves its server and the node's ports close in ufw, these stay open:
// one of them may be among the node's (443, 8443, the protocols' spare ports). panel is the
// panel's port in its settings (0: the one it was installed with), sub a port of its own for
// subscriptions (0: none).
func portsCmd(ctx context.Context, set *settings.Settings, stdout io.Writer) error {
	a, err := set.Address(ctx)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(struct {
		Panel int `json:"panel"`
		Sub   int `json:"sub"`
	}{a.PanelPort, a.SubPort})
}
