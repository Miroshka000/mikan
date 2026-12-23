package v3auth

import (
	"context"
	"time"
)

// Resources an operation's object can be of: the resource values of spec/addons. A user is a
// subscription, an account is a Telegram account by its tg_id, a chat is a chat id of Telegram, a
// top-up is a payment to the balance.
const (
	ResourceUser      = "user"
	ResourceAccount   = "account"
	ResourceChat      = "chat"
	ResourceNode      = "node"
	ResourceTariff    = "tariff"
	ResourcePackage   = "package"
	ResourcePromocode = "promocode"
	ResourceCampaign  = "campaign"
	ResourceAppReport = "app_report"
	ResourcePayment   = "payment"
	ResourceTopup     = "topup"
)

// SubscriptionStore answers what the panel's own tables say of a subscription or an account.
type SubscriptionStore interface {
	// OwnerOf is the tg_id of the account a subscription belongs to (tg_links): ErrNotFound
	// for a subscription without one and for one that does not exist.
	OwnerOf(ctx context.Context, userID int64) (int64, error)
	// InSegment says in one SQL query whether the object is in seg, a segment of iid's grant whose
	// annotations are those iid itself put: a subscription of kind
	// user, or an account of kind account with at least one subscription in it. Every
	// non-empty list of seg must hold; an object that does not exist is in none.
	InSegment(ctx context.Context, iid, kind string, id int64, seg Segment) (bool, error)
	// ReportUser is the subscription an app's problem report is of: ErrNotFound for a report
	// that does not exist.
	ReportUser(ctx context.Context, reportID int64) (int64, error)
}

// ObjectKey names one object: its resource and its canonical decimal id.
type ObjectKey struct {
	Kind string
	ID   string
}

// DeliveredEvent is an event of the feed that the installation got (§7.3), as the event
// selector needs it.
type DeliveredEvent struct {
	// Scope is the events.*:read scope it was delivered by: it must still be granted.
	Scope string
	// Objects are the subscribers the event's envelope names by the contract (spec.EventType,
	// Subject): the subscription and the account of a payment and of user.*, the account of a
	// top-up. What its data names, a tariff or a device, is no object of the event.
	Objects []ObjectKey
}

// EventStore reads the event feed.
type EventStore interface {
	// DeliveredEvent is the event eventID as delivered to iid, while the feed keeps it (seven
	// days before now); ErrNotFound for an event iid did not get or that has left the feed.
	DeliveredEvent(ctx context.Context, iid, eventID string, now time.Time) (DeliveredEvent, error)
}

// ChatGrantStore is the chats the admin gave an installation for bot:chats (§8.9).
type ChatGrantStore interface {
	// ChatGranted: chatID is given to iid now; a revoked or migrated chat is not.
	ChatGranted(ctx context.Context, iid string, chatID int64) (bool, error)
}

// AccountHandles turn an installation's handles acc_… back (§4.7).
type AccountHandles interface {
	// Account is the tg_id handle stands for in iid: ErrNotFound for anything iid was not given
	// itself, another installation's handle among it.
	Account(ctx context.Context, iid, handle string) (int64, error)
}

// ObjectStores are what the resolver reads; each is a single query per call.
type ObjectStores struct {
	Access        ObjectAccessStore
	Subscriptions SubscriptionStore
	Events        EventStore
	Chats         ChatGrantStore
	Handles       AccountHandles
}
