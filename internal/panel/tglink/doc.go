// Package tglink links subscriptions to Telegram accounts: whose an address is (UserOfAddress), and
// who owns a subscription from now on (Link, Transfer, Unlink). A subscription has one owner. Its
// address or a code for it is no proof of being the owner, as it gets forwarded and shown on
// screenshots, so one that has an owner moves with the owner's yes alone; asking for it is the
// caller's.
package tglink
