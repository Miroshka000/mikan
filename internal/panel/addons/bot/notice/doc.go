// Package notice makes the notices to the holder of the bot (spec §7.5; events.yaml, notices): what a
// subscriber should hear of an event of the feed, for the holder to write out and send.
//
// A notice is worked out as it is given and not as its event is written: the variables of the text
// are those of the subscription now, by the same count as in the answers about an account (package
// account), and a reminder that is a day old or no longer true is not given. It goes only to an
// account that wrote to the bot and did not block it (ScanAddonEvents), tells of a subscription only
// while that account has it, and follows the admin's switches of the reminders. It never names the way
// of a payment, its number or a link.
//
// A notice of what the subscriber did comes with an interaction of the account for ten minutes; the
// others open nothing.
package notice
