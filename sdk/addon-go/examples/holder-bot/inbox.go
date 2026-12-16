package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	pollPath       = "/api/v1/addon/inbox/poll"
	ackPath        = "/api/v1/addon/inbox/ack"
	replyPathFmt   = "/api/v1/addon/inbox/%s"
	laneEvents     = "events"
	laneControl    = "control"
	eventsBatch    = 100 // in-flight limit of the events lane (the addons-v3/runtime docs)
	controlBatch   = 1
	defaultPollMax = 25 * time.Second
)

type inboxItem struct {
	ID    json.RawMessage `json:"id"`
	Lease string          `json:"lease"`
	Lane  string          `json:"lane"`
	Kind  string          `json:"kind"`
	Body  json.RawMessage `json:"body"`
}

type pollReply struct {
	Items []inboxItem `json:"items"`
}

func (b *bot) poll(ctx context.Context, lane string, maxItems int) ([]inboxItem, error) {
	wait := b.session.pollWait()
	if wait <= 0 {
		wait = defaultPollMax
	}
	var reply pollReply
	err := b.panel.do(ctx, panelRequest{
		method: http.MethodPost,
		path:   pollPath,
		body:   map[string]any{"lanes": []string{lane}, "max": maxItems, "wait_ms": wait.Milliseconds()},
	}, &reply)
	return reply.Items, err
}

// pollLoop runs one lane. Events and control get separate loops so that a
// batch of 100 notices never delays a configure item with a 10-60 s deadline.
func (b *bot) pollLoop(ctx context.Context, lane string, maxItems int, handle func(context.Context, []inboxItem) error) error {
	for attempt := 0; ; {
		items, err := b.poll(ctx, lane, maxItems)
		if err == nil {
			err = handle(ctx, items)
		}
		if err == nil {
			attempt = 0
			continue
		}
		if ctx.Err() != nil || isFatal(err) {
			return err
		}
		b.log.Warn("inbox lane failed", "lane", lane, "err", err)
		if err := pause(ctx, attempt); err != nil {
			return err
		}
		attempt++
	}
}

func (b *bot) eventsLoop(ctx context.Context) error {
	return b.pollLoop(ctx, laneEvents, eventsBatch, b.handleEvents)
}

func (b *bot) controlLoop(ctx context.Context) error {
	return b.pollLoop(ctx, laneControl, controlBatch, b.handleControl)
}

// handleEvents processes items in id order and acks up to the last one that
// succeeded. Delivery is at-least-once: whatever is not acked comes back after
// the 60 s lease, so a failed notice is retried without extra bookkeeping.
func (b *bot) handleEvents(ctx context.Context, items []inboxItem) error {
	var done int64
	var failure error
	for _, item := range items {
		id, err := eventID(item)
		if err == nil {
			err = b.skipPermanent(item, b.handleEvent(ctx, item))
		}
		if err != nil {
			failure = fmt.Errorf("event %s: %w", item.ID, err)
			break
		}
		done = id
	}
	if done > 0 {
		if err := b.ack(ctx, done); err != nil {
			return err
		}
	}
	return failure
}

func (b *bot) handleEvent(ctx context.Context, item inboxItem) error {
	switch item.Kind {
	case "bot.notice":
		return b.handleNotice(ctx, item.Body)
	case "gap":
		// The example keeps no state derived from events, so it has nothing to
		// catch up on; a stateful addon would re-read lists here (the addons-v3/reference/events docs).
		b.log.Warn("events gap: some notices expired before delivery")
		return nil
	default:
		b.log.Info("event kind not handled", "kind", item.Kind)
		return nil
	}
}

// skipPermanent drops errors that a redelivery cannot fix: a subscriber who
// blocked the bot or a refusal of the proxy would otherwise hold the cursor
// and stall every later notice. Transient errors stay, and the item returns.
func (b *bot) skipPermanent(item inboxItem, err error) error {
	if err == nil || transient(err) {
		return err
	}
	b.log.Warn("event skipped", "id", string(item.ID), "kind", item.Kind, "err", err)
	return nil
}

func transient(err error) bool {
	var problem *apiError
	if errors.As(err, &problem) {
		return problem.retryable()
	}
	var tgErr *botError
	if errors.As(err, &tgErr) {
		return tgErr.retryable()
	}
	return true // network and context errors
}

// eventID parses the item id of the events lane: ack moves a numeric cursor
// (the addons-v3/runtime docs), so the id must be a number there.
func eventID(item inboxItem) (int64, error) {
	var n json.Number
	if err := json.Unmarshal(item.ID, &n); err != nil {
		var s string
		if err := json.Unmarshal(item.ID, &s); err != nil {
			return 0, fmt.Errorf("event id %s: %w", item.ID, err)
		}
		n = json.Number(s)
	}
	return strconv.ParseInt(n.String(), 10, 64)
}

func (b *bot) ack(ctx context.Context, upto int64) error {
	return b.panel.do(ctx, panelRequest{
		method: http.MethodPost,
		path:   ackPath,
		body:   map[string]any{"lane": laneEvents, "upto": upto},
	}, nil)
}

// itemReply is the answer to one leased item (the addons-v3/runtime docs).
type itemReply struct {
	OK     bool       `json:"ok"`
	Result any        `json:"result,omitempty"`
	Error  *itemError `json:"error,omitempty"`
}

type itemError struct {
	Code  string `json:"code"`
	Retry bool   `json:"retry"`
}

func (b *bot) reply(ctx context.Context, lease string, r itemReply) error {
	return b.panel.do(ctx, panelRequest{
		method: http.MethodPost,
		path:   fmt.Sprintf(replyPathFmt, url.PathEscape(lease)),
		body:   r,
	}, nil)
}
