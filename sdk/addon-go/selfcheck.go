package addon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const selfCheckFlag = "--mikan-self-check"

// SelfCheck answers the host that asks an image what is in it before it is put to work: with
// --mikan-self-check among the arguments it prints the ref, the version and the range of the addon
// API of the manifest as one line of JSON and gives true, and the program is to exit. It uses no
// network and no files. Call it first in main, before flag.Parse, which knows no such flag.
func SelfCheck(raw []byte) bool { return selfCheck(raw, os.Args[1:], os.Stdout, os.Stderr) }

// selfCheck prints nothing on out for a manifest that is none, which the host takes for a refusal.
func selfCheck(raw []byte, args []string, out, faults io.Writer) bool {
	if !slices.Contains(args, selfCheckFlag) {
		return false
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		_, _ = fmt.Fprintln(faults, "mikan: the manifest in the program:", err)
		return true
	}
	line := json.NewEncoder(out)
	line.SetEscapeHTML(false) // the range has < and > in it
	if err := line.Encode(struct {
		Ref      string `json:"ref"`
		Version  string `json:"version"`
		AddonAPI string `json:"addon_api"`
	}{m.Ref, m.Version, m.Requires.AddonAPI}); err != nil {
		_, _ = fmt.Fprintln(faults, "mikan:", err)
	}
	return true
}
