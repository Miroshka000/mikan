package hostchan

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"mikan/internal/fsutil"
)

const (
	// updateDir is where the unit of the host's updates takes its requests.
	updateDir = "update"
	// doAddons is what a request says the host is to do for the addons; one for an update says nothing.
	doAddons = "addons"
)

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
	raw, err := json.Marshal(map[string]string{"at": c.now().UTC().Format(time.RFC3339), "do": doAddons})
	if err != nil {
		return err
	}
	if err := c.putBy(fsutil.WriteNewFileAtomic, updateDir, raw); !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// IsAddonsWake: raw is a request WakeAddons made, not an update somebody waits for.
func IsAddonsWake(raw []byte) bool {
	var asked struct {
		Do string `json:"do"`
	}
	return json.Unmarshal(raw, &asked) == nil && asked.Do == doAddons
}
