// Package values puts the panel's own values in the place of the {{mikan:…}} placeholders of a
// bot's message (§8.3): the link of a subscription, its QR code, the address of the Mini App. An
// addon sends a subscriber his link this way and never sees it.
//
// A message goes through it in this order. Parse or FromEntities reads each text of it, Find
// tells the placeholders of a text and Whole the one a field is; Resolver.Resolve reads the
// values of them all at once, for the one who gets the message; Expand puts them in. What an
// addon must not get back is Values.Known.
package values
