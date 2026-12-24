// Package telegram is Telegram's Bot API for tests: one fake for the panel's gateway, the
// Bot API proxy of the addons and the bots behind them, so that all of them are held to the
// same Telegram.
//
// Server is an http.Handler. Tests put it behind httptest and give its address to the panel
// (MIKAN_TG_API) or to tgapi.NewClient. People write to the bot with Say, SendPicture, Press
// and Pay, or a test pushes an update of its own with Push; what the bot did is in the journal
// (Calls, Until).
//
// It keeps to what Telegram does where that decides something:
//
//   - getUpdates hands out what no offset has confirmed, again and again;
//   - an answer to a send is the message Telegram made of it: the text without its markup, the
//     entities counted in UTF-16, the message it replies to, new file ids for a known picture;
//   - only the bot's own messages are edited, the same content is "not modified", and nothing
//     older than 48 hours is deleted;
//   - a chat that blocked the bot answers 403, one that became a supergroup says where it is
//     now, and Refuse makes any method answer as the test wants, a 429 with its pause included;
//   - the bot asks who is in a channel only as its admin, and in no chat it is not in;
//   - Config.Limited holds it to Telegram's limits on messages.
//
// Outside a test it is the program test/fakes/cmd/telegram, and its image.
//
// What it does not do: it takes no parse mode but HTML, puts no entities on bare links, and
// writes to any private chat, one that never wrote to the bot included. A method it does not
// know gets 404 and is in Unknown: a test ends with Unknown empty. Answer teaches it one.
package telegram
