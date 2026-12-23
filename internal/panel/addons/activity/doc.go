// Package activity counts what addons of protocol v3 read of personal data and what the panel refused
// them, by the hour (spec §6.9): the admin sees it with their changes, which are in the journal, their
// messages (addon_bot_use) and what they sent out (addon_egress_log).
//
// A read is an answer, a batch of events or the notices of the bot's holder with fields of class pii or
// credential in them, under a scope and the selector that opened the objects. A refusal is a code of
// errors.yaml, or a status, of an operation. Every name is one of the contract's: an addon cannot make
// one up, so an hour of an installation has a bounded number of rows.
//
// The counts are in memory and go to the database once a minute (Recorder.Run), so no answer to an
// addon waits for them.
package activity
