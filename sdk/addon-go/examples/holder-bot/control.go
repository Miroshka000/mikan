package main

import (
	"context"
	"fmt"
)

// handleControl answers items of the control lane one by one (the addons-v3/runtime docs).
func (b *bot) handleControl(ctx context.Context, items []inboxItem) error {
	for _, item := range items {
		if err := b.reply(ctx, item.Lease, b.controlReply(ctx, item)); err != nil {
			return fmt.Errorf("reply to %s: %w", item.Kind, err)
		}
		if item.Kind == "stop" {
			// Stop after the reply, so the panel sees the item done and does not
			// count the exit as a crash.
			b.stop()
		}
	}
	return nil
}

func (b *bot) controlReply(ctx context.Context, item inboxItem) itemReply {
	switch item.Kind {
	case "configure":
		result, err := b.configure(item.Body)
		if err != nil {
			b.log.Warn("configure item rejected", "err", err)
			return itemReply{OK: false, Error: &itemError{Code: "bad_body"}}
		}
		return itemReply{OK: true, Result: result}
	case "check":
		return itemReply{OK: true, Result: b.check(ctx)}
	case "settings.changed":
		// Every save comes here, forced and unchecked ones too: the values in
		// GET /api/v1/addon/settings are the ones to work with.
		if err := b.reloadSettings(ctx); err != nil {
			b.log.Warn("settings reload failed", "err", err)
			return itemReply{OK: false, Error: &itemError{Code: "reload_failed", Retry: true}}
		}
		return itemReply{OK: true}
	case "grant.changed":
		// A chat granted or revoked on the addon page arrives here (the addons-v3/bot docs).
		if err := b.chats.reload(ctx, b.panel); err != nil {
			b.log.Warn("staff chats reload failed", "err", err)
			return itemReply{OK: false, Error: &itemError{Code: "reload_failed", Retry: true}}
		}
		return itemReply{OK: true}
	default:
		// stop, lifecycle.migrate and kinds of newer panels: nothing to do here.
		return itemReply{OK: true}
	}
}
