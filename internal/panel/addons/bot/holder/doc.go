// Package holder is what the panel does for the addon of protocol 3 that holds the bot (§8.2): it
// takes the bot's updates (Router), keeps them for the holder as the addon may see them, and gives
// them out as getUpdates does (Holder.Poll).
//
// An update on its way in: a press of the panel's own button (~) goes to the panel (Presses), whoever
// holds the bot, an update of the infrastructure admin's chat to nobody, and a code or an address of a
// subscription is acted on by the panel (Linker). The message is noted in the ledger, so that the
// holder may answer and delete it, and what the addon may not see is cut out (package echo). Only then
// the update is stored, so the buffer holds no code and no address.
//
// On its way out every update gets the field mikan: the handle of its account and an interaction,
// which open the account's operations for a while (§4.7). The interaction is made of the update, so
// an update given again carries the same one.
//
// While an addon of protocol 2 holds the bot, or nobody, the updates go where they went before. Those
// that came while nobody held it are the official bot's alone: they go through the same steps before
// its first getUpdates.
package holder
