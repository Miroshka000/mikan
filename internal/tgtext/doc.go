// Package tgtext reads the text of a message the way Telegram reads it. An addon that holds the
// bot sends its texts through the panel, and the panel has to know what a person will see: which
// addresses are in there, and where a value of the panel's own may go (spec §8.3). So it takes the
// markup apart itself, checks the Text that comes of it, and sends that: the text with its
// entities, never the source with parse_mode. Where this package and Telegram read a markup in
// two ways the message looks odd, and still nothing unchecked is in it.
//
// Parse reads a source in one of Telegram's three markups or a plain text, FromEntities a text
// that came with entities. Both refuse what Telegram refuses, in its words, and give the form
// Telegram itself would make of it: cleaned (Clean) and with entities it has nothing to drop
// from (settle). Splice puts something else in the place of pieces of a text, Edit does it for
// the entities of a message that came from Telegram, whatever types and fields they have.
//
// Links finds every address in a text, those Telegram will make a link of itself among them, and
// Defuse takes the link off these. Which address is allowed is not for this package to say.
//
// # Offsets
//
// An Entity is laid out in UTF-16 units, as the Bot API has it, and Len counts them. A Range and
// a Replacement are in bytes of Plain, as Go slices it and package strings finds things in it.
//
// # How it is known
//
// The markup is documented (core.telegram.org/bots/api, Formatting options), its edges are not:
// they follow TDLib, the library Telegram's Bot API server is built on, as far as it is known by
// heart. testdata/telegram has the cases, what is expected of each, and room for what Telegram
// says: record sends them there with a test bot, and TestRecorded compares.
//
// # What Telegram does to a text it gets with entities
//
//   - It cuts spaces and line breaks at both ends, and drops entities with nothing but those
//     inside.
//   - It makes entities of its own: links of the addresses in the text, mentions of @names.
//   - It passes over some entities it is sent: a custom_emoji from a bot with no right to it, a
//     text_mention of an account the bot does not know, maybe a date_time over a long text. What
//     was under them is then plain text, and an address there becomes a link. Only code and pre
//     keep an address from that, and only among the first hundred entities: settle sees to it
//     that there are no more.
package tgtext
