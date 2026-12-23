// Package chats is the groups and channels the admin grants to an addon that holds the bot, for it to
// publish in by its scope bot:chats (spec §8.9).
//
// The admin names a chat, and the panel asks Telegram of it as the service's bot (Check): the bot may
// post there, and a Telegram account of the admin's is its creator or an administrator. So the chat of
// an addon's author cannot be granted, nor one the panel uses itself: the admin's own, those of the
// alerts and of the status, the channel subscribers must join. What the addon reads and could post there
// the admin sees and confirms; that is the API's (package api).
//
// The proxy of the Bot API asks at each call whether the chat is open (Topics), so what is taken back is
// closed from the next one, and so is a chat the panel has since taken for itself, whichever of its
// names the setting has: Telegram tells the number (names.go). What the chats are called follows
// Telegram too (refresh.go). When Telegram says that the bot is out of a chat, or that the chat has
// another number, the panel takes it back itself and keeps why (Lost).
package chats
