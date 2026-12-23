// Package links is the policy of links (spec §8.3): which addresses a message of an addon's may
// bring to a subscriber. It names what is allowed and refuses the rest, the schemes of apps
// (clash://, happ://) with it: an app that opens one takes a stranger's config, so only the panel
// makes such a link, by a placeholder.
//
// # What is allowed
//
//   - The panel's domain and the subscriptions' one, on the ports they are served at. An anchor
//     there is a name of a place on the page and nothing more: in …/tg#tgWebAppData=… it would be
//     somebody else's sign-in. The addons' domain is not the panel's: its pages are the addon's own.
//   - The hosts the admin approved: of contributes.bot.links in the build in force, and of the
//     settings with x-mikan-links. Each is that very name on any port, over https.
//   - t.me of the service's bot, of the support and of the chats granted to the installation.
//   - The support's address, the invoices the installation made for the recipient, and for the
//     holder of the bot what the admin wrote in the bot's setup and in the shop. Each of these is
//     matched as a whole: its host is not opened.
//
// The addons' domain and the names the panel had before are in none of these, whoever named them.
//
// # What is sent
//
// An address by a rule is taken apart strictly and put together anew, and one matched as a whole is
// given in the admin's own writing. The caller sends what Check gives and never what it was asked
// about, so it does not matter how Telegram or a browser would have read that.
package links
