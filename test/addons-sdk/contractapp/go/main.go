// Command go is the addon of the checks of the contract (spec §13.6) on the Go SDK. ../ts and ../py do the
// same on theirs: what one of them tells for a scenario, the others have to tell as well.
//
//	CONTRACT_SCENARIO  what to do: grant, keys, calls or events
//	CONTRACT_USER      the subscription of keys, and the one of events whose event ends the program
//
// What came of it are lines of JSON on stdout; the journal of the SDK is on stderr.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/events"
	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
)

// callEvery is the pace of the scenario calls: far below the rate of an installation.
const callEvery = 200 * time.Millisecond

func main() {
	scenario := os.Getenv("CONTRACT_SCENARIO")
	user, _ := strconv.ParseInt(os.Getenv("CONTRACT_USER"), 10, 64) // 0: the scenario takes none
	app := addon.New()
	switch scenario {
	case "grant":
		app.Go(scenario, grant)
	case "keys":
		app.Go(scenario, func(c *addon.Ctx) error { return keys(c, user) })
	case "calls":
		app.Go(scenario, calls)
	case "events":
		takeEvents(app, user)
	default:
		fmt.Fprintf(os.Stderr, "no scenario %q\n", scenario)
		os.Exit(2)
	}
	if app.Run(context.Background()) != nil {
		os.Exit(1)
	}
}

func tell(what map[string]any) {
	raw, err := json.Marshal(what)
	if err != nil {
		panic(err) // words and numbers alone
	}
	fmt.Println(string(raw))
}

// outcome is what became of a call, by the same word in every language.
func outcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, api.ErrScope):
		return "scope"
	case errors.Is(err, api.ErrUnsupported):
		return "unsupported"
	}
	return "failed"
}

// grant looks at what the admin gave, and calls what he did not give and what no panel has yet. It writes
// the credential into its journal, as an author who prints all he has does.
func grant(c *addon.Ctx) error {
	bootstrap, err := os.ReadFile(os.Getenv("MIKAN_BOOTSTRAP_FILE")) //nolint:gosec // G703: the host names the file
	if err != nil {
		return err
	}
	c.Log.Info("the addon starts with "+strings.TrimSpace(string(bootstrap)), "bootstrap", string(bootstrap))
	alert, _ := api.OperationOf("send-addon-alert")
	later := api.Operation{ID: "of-3-9", Method: http.MethodGet, Path: "/api/v1/of-3-9", Since: "3.9"}
	tell(map[string]any{
		"can":   map[string]bool{"users:grant": c.Can("users:grant"), "alerts:send": c.Can("alerts:send")},
		"alert": outcome(c.API.Do(c, &alert, api.Request{Body: map[string]any{"text": "stand"}}, nil)),
		"later": outcome(c.API.Do(c, &later, api.Request{}, nil)),
	})
	return nil
}

// keys gives a day twice under one name, which is one action.
func keys(c *addon.Ctx, user int64) error {
	give := func() string { return outcome(giveDay(api.WithKey(c, "stand-"+strconv.FormatInt(user, 10)), c, user)) }
	first := give()
	tell(map[string]any{"first": first, "again": give()})
	return nil
}

func giveDay(ctx context.Context, c *addon.Ctx, user int64) error {
	day := int64(1)
	_, err := c.API.Users.ExtendUser(ctx, user, api.ExtendInputBody{Days: &day})
	return err
}

// calls reads one key again and again. A call the SDK has given up is no reason to end.
func calls(c *addon.Ctx) error {
	for {
		_, err := c.KV.Get(c, "beat")
		if errors.Is(err, kv.ErrNotFound) {
			err = nil
		}
		tell(map[string]any{"call": outcome(err)})
		select {
		case <-c.Done():
			return nil
		case <-time.After(callEvery):
		}
	}
}

// takeEvents gives a day to every new subscription. At that of fatal the program ends once the day is
// given, before the panel can hear that the event is handled.
func takeEvents(app *addon.App, fatal int64) {
	addon.On(app, events.UserCreated, func(c *addon.Ctx, e events.Event[events.UserCreatedData]) error {
		user := e.Subject.User
		if err := giveDay(c, c, user); err != nil {
			return err
		}
		tell(map[string]any{"event": e.ID, "user": user})
		if user == fatal {
			os.Exit(3)
		}
		return nil
	})
	app.Gap(func(_ *addon.Ctx, g events.Gap) error {
		tell(map[string]any{"gap": map[string]int64{"after": g.After, "resume": g.Resume}})
		return nil
	})
}
