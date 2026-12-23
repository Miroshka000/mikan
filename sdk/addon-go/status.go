package addon

import (
	"regexp"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
)

var statusCodes = regexp.MustCompile(contract.CodePattern)

// Degraded shows the admin on the addon's card that something is wrong which it cannot mend itself,
// until Recovered with the same code. code is the addon's own, such as partner_api_down: a-z, 0-9,
// _ and ., up to 64 characters; message is a plain text up to 500 characters by language, ru and
// en. Of several troubles the card shows the latest. The panel hears of them no more than once in
// 10 seconds, and again after the addon has started anew.
func (c *Ctx) Degraded(code string, message map[string]string) {
	if !statusCodes.MatchString(code) {
		c.Log.Error("Degraded: the code is not one the panel takes", "code", code)
		return
	}
	c.run.runner.Status().Report(code, message)
}

// Recovered ends a trouble of Degraded.
func (c *Ctx) Recovered(code string) { c.run.runner.Status().Clear(code) }
