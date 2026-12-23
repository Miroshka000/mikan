// Package ask is what the panel asks the subscribers with buttons of its own (§8.5): the owner of a
// subscription, whether it may go to another account or is to be taken off theirs. A code or an address
// of a subscription is no proof of being its owner, and an addon's word is none either, so a
// subscription that has an owner moves with the owner's yes alone. So does the money of a balance an
// addon that is not mikan's own would spend.
//
// A question lives in the database, for an hour, and outlives a restart of the panel. Its buttons carry
// ~0:, which no addon may set, and a nonce no addon is shown. An answer counts once, from the chat and
// under the message the panel sent it with, and while the installation that asked has the right it asked
// by: a suspension, a stop and a removal end its questions. One that is over before Telegram took it is
// not sent, and an account is asked about its balance so many times an hour (balanceAsksPerHour).
//
// Questions.Ask asks, a Handler of each kind has the words and does what was asked, and
// Questions.Press takes the presses from the bot's updates.
package ask
