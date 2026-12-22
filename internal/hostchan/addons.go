package hostchan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// updateDir is where the unit of the host's updates takes its requests.
const updateDir = "update"

// WakeAddons has the host look at what the panel asks of the addons: the queue of protocols 1 and 2
// and want.json of protocol 3. The unit of the updates wakes up on its request, so the addons need
// no unit of their own. A request that waits already stays as it is, an update the admin asked for
// above all: the host looks at the addons after it.
func (c *Channel) WakeAddons() error {
	if c == nil || c.dir == "" {
		return ErrUnavailable
	}
	if _, err := os.Stat(filepath.Join(c.dir, updateDir, request)); err == nil {
		return nil
	}
	raw, err := json.Marshal(map[string]string{"at": c.now().UTC().Format(time.RFC3339), "do": "addons"})
	if err != nil {
		return err
	}
	return c.put(updateDir, raw)
}
