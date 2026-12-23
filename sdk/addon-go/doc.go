// Package addon is the runtime of an addon of the mikan panel: it keeps the session, takes the
// work from the panel's queue and answers it, and gives the handlers the panel's API, the store,
// the settings and the secrets by what the admin has approved.
//
//	//go:embed mikan.addon.json
//	var manifest []byte
//
//	func main() {
//		if addon.SelfCheck(manifest) {
//			return
//		}
//		a := addon.New(addon.WithManifest(manifest))
//		addon.On(a, events.PaymentPaid, func(c *addon.Ctx, e events.Event[events.PaymentPaidData]) error {
//			days := c.Settings.Int("bonus_days")
//			_, err := c.API.Users.ExtendUser(c, e.Subject.User, api.ExtendInputBody{Days: &days})
//			return err
//		})
//		if a.Run(context.Background()) != nil {
//			os.Exit(1)
//		}
//	}
//
// An event may come more than once. The changes made with the context of its handler carry a key
// made of the event's id, so a repeat of the handler changes nothing twice, as long as it makes
// the same calls in the same order; api.WithKey names a call whose place may vary.
package addon
