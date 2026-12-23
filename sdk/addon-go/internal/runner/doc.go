// Package runner is the working life of an addon: it polls the lanes the grant gives, has the
// author's handlers take the items, answers and acks them, and stops without losing any (spec
// §12.3).
//
// Synchronous lanes are taken in parallel by two waiting polls each, control one item at a time,
// events in the order of the feed. An event is acked after its handler and never before, so one
// that was not handled comes again; its calls carry the same idempotency keys then.
package runner
