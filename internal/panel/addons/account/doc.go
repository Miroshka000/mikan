// Package account answers the operations of the addon API about the account of an interaction
// (/api/v1/accounts/{account}/…, spec §4.7, §16.9.3) and the shop it buys in. It counts nothing of
// its own: what is on sale and for how much is billing's, the words are model's and bottext's, so
// an addon's bot offers what the Mini App does and an invoice asks the price that was offered.
//
// Every call takes the Telegram account from the caller, who has it from the interaction and never
// from the request, and checks that a subscription named beside it is the account's: another's and
// one that does not exist are the same ErrNotFound.
package account
