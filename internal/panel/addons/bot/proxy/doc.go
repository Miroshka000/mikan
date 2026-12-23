// Package proxy reads the calls of the Bot API that an addon makes as the service's bot (§8.2). It
// lets through what bot_methods.yaml names (package rules) and makes every call anew: the body that
// goes to Telegram holds nothing that was not read by a rule and put there, so two readings of one
// request, the panel's and Telegram's, cannot differ.
//
// Handler is the way of a call:
//
//	Callers.BotCaller          // whose token it is, counted before the database is asked
//	Holder.Track, Admit        // it holds the bot; a suspension from now on ends the call
//	Parser.Parse               // the method, the parameters, their rules; the files on the disk
//	Usage.Count                // a call an update or a notice gave, or one of the rate
//	allowed                    // the chat, its topic, the messages and the files, by the database
//	Call.Check                 // placeholders, addresses, lengths: the body for Telegram
//	Usage.Spend                // messages_per_day, for the messages of the addon's own idea
//	send                       // to Telegram in the turn of the chat, once
//	answered                   // the ledger, the blocked chats; the answer without what is not the addon's to see
//
// A call the panel answers itself (rules.CallLocal) ends after Usage.Count. The files subscribers sent the
// bot go by a way of their own (serveFile). Parser and Call ask neither
// Telegram nor the database, but for what Checks brings.
//
// The errors are *Refusal, the answer to give, a *v3auth.Problem, which becomes one, or anything else
// for a failure of the panel's own and for the end of the context.
package proxy
