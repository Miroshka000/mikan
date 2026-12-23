// Package v3pay is the panel's side of payment.provider (spec §8.14, §16.3; the internal contract in
// points.yaml): the payment adapters of protocol v3 as payment methods.
//
// # Methods
//
// A payment method is an installation of the catalog whose build in force contributes payment. All
// that is shown of it, the currencies it takes, what it can do and where it may lead a buyer is what
// its signed manifest says, never the running adapter. A method is offered (Method.Ready) while the
// admin has it on, its required settings and all its secrets have a value, its grant holds and a poll
// serves the payments lane. The switch is a column of the settings (SetEnabled), apart from the form:
// a save does not touch it, and it makes no rev.
//
// # Items
//
// Check, Invoice, Status, Webhook and Refund each put an item into the payments lane of the inbox and
// wait for the answer, 40 seconds at most and no longer than the caller's context lets them. An item
// carries the settings that are no secret and the names of the secrets: the value of one is never in an
// item, in an error or in the log. The buyer's Telegram id and address go only to an adapter that has
// the capability for them.
//
// An answer is read by the form of the contract, and what it has beyond that is ignored. Whatever goes
// wrong with the adapter is an *Error: its own code, or the panel's when it did not answer or
// answered nonsense. Retry tells a refusal from a method that may answer later. A page of payment
// outside checkout_hosts is refused, so an adapter cannot lead a buyer anywhere its consent did not
// name.
//
// # Webhooks
//
// The panel takes a provider's notification, WebhooksMax of a method at once and WebhooksPerSecond, so
// that its lane and its requests have room for the buyers, and a part of those from one address, so that
// a stranger's leave room for the provider's (billing counts them), and hands it to the adapter without
// the headers of the connection and of proxies. A header that came with the very value of a secret is
// taken out, and the adapter gets the secret's name in its place, in a field no sender can write to.
// What a webhook says is no proof of a payment: billing asks Status. Known tells the address of a method
// that does not answer now, or is not moved to v3 yet, from one of nobody's.
//
// The queries are v3store's (Payments) and the secrets v3secrets's. Nothing here holds a transaction
// while it waits for an adapter.
package v3pay
