// Package echo takes out of what Telegram answers, and of the updates it sends, what the addon
// that holds the bot may not see (§8.3): it stands between the Bot API and the holder, on the
// one way out.
//
// Values. A placeholder of the panel ({{mikan:sub_link}}) becomes a value only on its way to
// Telegram, and Telegram's answer repeats the message with the value in it. A subscriber sends
// the address of a subscription, or the code that links one, and it comes back in updates and
// in quoted messages. Every string of the JSON is looked through, whatever its field, so a
// field the contract has not heard of hides nothing:
//
//	an address behind the path of the  by the path, on any host; that of the Mini App back to
//	  panel's subscriptions              its placeholder
//	what the call itself put in        by value (Known), back to its placeholder
//	an address with a subscription's   by the token, on any host, an app's link around it
//	  token, or the token alone          included; the database says whose words are tokens
//	an imported link                   by the token, by the old panel's path, or by its signature
//	happ://crypt…                      by its form
//	the bot's own token                by value, its secret part: Telegram repeats none, an error
//	                                     about the panel's call of it might
//	a code that links a subscription   by its signature (LinkCode), an expired one too; what is
//	                                     left is /start, as if it came without the code
//
// A string is also read with its %XX decoded, with the escapes of JSON taken off, and out of
// base64, as apps' links carry an address. The offsets of a text's entities follow its text.
//
// Messages. A quoted message stays only when the installation's Ledger knows it: another's
// would come with the answer. A pinned one it does not know comes as Telegram itself shows a
// message it cannot give, by its chat and number.
//
// Pictures. A picture of a QR code the panel sent (Media) loses the ids it could be sent or
// fetched by. The panel knows it by Telegram's answer; while there is none, any picture of the
// bot's from that chat and time loses them.
//
// What is not one JSON document in UTF-8 is an error (ErrUnreadable) and not passed on.
// Everything that was not cut out stays as Telegram wrote it: the order of fields, numbers
// longer than a float holds, fields and types nobody here knows.
package echo
