// Package proxy reads the calls of the Bot API that an addon makes as the service's bot (§8.2). It
// lets through what bot_methods.yaml names (package rules) and makes every call anew: the body that
// goes to Telegram holds nothing that was not read by a rule and put there, so two readings of one
// request, the panel's and Telegram's, cannot differ.
//
// It asks neither Telegram nor the database, but for what Checks brings. A call goes this way:
//
//	call, err := parser.Parse(iid, method, r)  // the method, the parameters, their rules
//	defer call.Close()                         // its files on the disk
//	...                                        // the caller: Target against the database
//	out, err := call.Check(ctx, checks)        // placeholders, addresses, lengths
//	...                                        // the caller: the budget, the outbox, out.Body
//
// A call the panel answers itself (rules.CallLocal) needs no Check: Call.Params has what it asks.
//
// The errors are *Refusal, the answer to give, or anything else for a failure of the panel's own and
// for the end of the context.
package proxy
