// Package v3alerts is what addons of protocol v3 tell the admin (spec §8.8, alerts:send): the panel
// keeps the last 200 alerts of each installation, shows them under its name and passes them on to the
// alert channels the admin has set up, one message a minute from an installation, unless he keeps them
// in the panel.
//
// How many alerts an addon may send is its budget alerts_per_day, spent before the call gets here. An
// addon writes neither to the admin's chats nor the frame of a message: it gives a text, and what it
// may look like in a channel is the business of who sends it (Options.Tell).
package v3alerts
