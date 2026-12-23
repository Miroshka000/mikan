// Package telegrambot is the subscribers' bot of the service, version 3: the menu, the shop and
// the notices, as the addon getmikan/telegram shows them. It holds the bot over the addon API
// (scope bot:holder) and knows of the panel only what that API answers: nothing of
// mikan/internal/panel is linked in (TestBotLinksNoPanel of cmd/mikan).
//
// # How an update becomes a screen
//
// Bot.Update takes an update of a private chat. What a tap changes is done at once, in the order
// of the taps (action); its screen waits for the chat's turn in the outbox, and a newer tap on the
// same message takes its place. A screen is drawn once from one Turn, the snapshot of the panel
// for that update, and a send that Telegram puts off sends the same screen again: a screen that
// opens an invoice opens one.
//
// The table of the commands is in route.go, a screen or an action of a tap each.
//
// # Texts
//
// A screen is HTML, and nothing gets into it but through safe (a value), Turn.Text (a text of the
// admin's with its variables) and Turn.Words (the admin's plain words, such as the description of
// a tariff). The panel refuses a message with a link it does not know. The screen is then drawn
// again without the admin's words, and the addon's card names the text that is at fault.
package telegrambot
