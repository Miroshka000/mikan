package tgate

import "mikan/internal/textutil"

// The gateway's own words, in the bot's language: to the admin about its chat and the
// token, and the reason a Stars payment is refused before it is made. The bot's screens
// have theirs in bottext.
type words struct {
	adminLinked, adminLinkFailed string
	// tokenConflict goes to the admin: another program takes this bot's updates.
	tokenConflict string
	payStale      string
	// emojiCodes heads the answer to /emoji in the admin's chat; emojiNone is the answer to
	// one that came without premium emoji.
	emojiCodes, emojiNone string
	// adminClosed answers the admin's chat instead of the bot, which does not get it.
	adminClosed string
}

var ru = words{
	adminLinked:     "✅ Чат подключён. Сюда будут приходить личные уведомления о состоянии инфраструктуры.",
	adminLinkFailed: "Не удалось подключить чат администратора. Создайте новую ссылку в панели.",
	tokenConflict:   "⚠️ Бот не получает сообщения: этот токен уже использует другая программа или сервер (старая панель, второй бот). Отправка работает, а нажатия и команды до бота не доходят.\n\nОстановите ту программу или выпустите новый токен в @BotFather (/revoke) и вставьте его в панели: Telegram → Подключение.",
	payStale:        "Счёт устарел. Откройте меню бота и оплатите заново.",
	emojiCodes:      "Коды премиум-эмодзи. Код в скобках вставляется в текст бота, число — в поле «Премиум-эмодзи» кнопки меню. Видны, если у владельца бота есть Telegram Premium.",
	emojiNone:       "Пришлите /emoji и премиум-эмодзи в одном сообщении: отвечу их кодами для текстов и кнопок бота.",
	adminClosed:     "Бот здесь не отвечает: в этот чат приходят личные уведомления панели, поэтому аддон, который ведёт бота, сообщений отсюда не получает. Чтобы пользоваться ботом с этого аккаунта, отключите чат в панели: Telegram → Сбои серверов → Чат администратора.",
}

var en = words{
	adminLinked:     "✅ Admin chat connected. Infrastructure alerts will be sent here.",
	adminLinkFailed: "Could not connect the admin chat. Create a new link in the panel.",
	tokenConflict:   "⚠️ The bot gets no messages: another program or server uses this token (an old panel, a second bot). Sending works, but taps and commands do not reach the bot.\n\nStop that program, or make a new token in @BotFather (/revoke) and paste it in the panel: Telegram → Connection.",
	payStale:        "The invoice is out of date. Open the bot's menu and pay again.",
	emojiCodes:      "Premium emoji codes. The code in brackets goes into a text of the bot, the number into a menu button's «Premium emoji» field. They show if the bot's owner has Telegram Premium.",
	emojiNone:       "Send /emoji with premium emoji in one message: I will answer with their codes for the bot's texts and buttons.",
	adminClosed:     "The bot does not answer here: this chat gets the panel's private alerts, so the addon that runs the bot does not receive messages from it. To use the bot from this account, disconnect the chat in the panel: Telegram → Server failures → Admin chat.",
}

// wordsFor is the words of lang (textutil.Lang: English for "en", Russian for anything else).
func wordsFor(lang string) *words { return textutil.ByLang(lang, &ru, &en) }
