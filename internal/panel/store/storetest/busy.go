package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// heldLongEnough is how long a request of an addon waits before every connection of theirs is taken to be held.
const heldLongEnough = 500 * time.Millisecond

// HoldAddons has requests of addons (store.ForAddon) hold every connection they share, until the test ends.
func HoldAddons(t *testing.T, st *store.Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(store.ForAddon(context.Background()))
	var ended []chan struct{}
	t.Cleanup(func() {
		cancel()
		for _, end := range ended {
			<-end
		}
	})
	for {
		took, end := make(chan struct{}), make(chan struct{})
		ended = append(ended, end)
		go func() {
			defer close(end)
			// It ends with the test, and changes nothing.
			_ = st.Tx(ctx, func(*db.Queries) error {
				close(took)
				<-ctx.Done()
				return errors.New("held")
			})
		}()
		select {
		case <-took:
		case <-time.After(heldLongEnough):
			return
		}
	}
}
