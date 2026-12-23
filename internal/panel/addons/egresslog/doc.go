// Package egresslog keeps what addons of protocol v3 send out: the journal the admin reads (spec
// §6.9, §10.4) and the day's budget egress_mib_per_day (§4.6). An addon has two ways out, and both
// come here:
//
//   - the egress proxy, a process without the database. It counts the bytes itself and writes files
//     into a spool (egress.Journal), which a worker of the panel takes in (Ingester.Run);
//   - net/fetch, which the panel carries out. A request first takes the most it may cost from the
//     day's budget (Store.Reserve), and once it is over it is settled by what it carried
//     (Store.Settle). A refused one stands in the journal alone (Store.RecordFetch).
//
// # The journal
//
// A row of addon_egress_log is what an installation did in an hour with one host, port and result by
// one way out. It holds neither the path nor the parameters of a request. An addon can make up any
// number of names, so an hour of an installation has egress.JournalHostsPerHour rows of names; the
// counts that come past them are kept under the mask that let the host through, else under other.
// What did not go through has half of those rows at most: names that lead nowhere cannot push the
// hosts an addon did reach out of the journal. A host the installation's list has by its exact name is
// never folded for want of room, however its connections end (egress.Row.Listed). Two writers at once may take the hour a row or two
// over its bound: that bounds the table and is no promise.
//
// The proxy reads what addons send, so nothing of the spool is taken on its word: egress.ReadSpool
// checks each line, rows of no installation are dropped, and every sum has an end.
//
// A name of an installation that led to a node, the panel or this server (egress.Names) comes by the
// spool as well: Store.OnNamesClosed hears of it, for the admin.
//
// # The budget
//
// One limit (Limit) bounds the sum of two counters, a row of addon_budget_use each: scope egress is the
// odometer of the proxy, the highest reading of the day, and scope net/fetch what the requests of the
// panel took. Reserve holds net/fetch to both. The proxy adds its own count to what net/fetch spent,
// which its policy carries (Store.Budgets). It learns the bytes of a tunnel as they pass, so a day may
// go over its limit by what passed before the one heard of the other. Once either is refused for it,
// Store.OnExhausted hears so.
package egresslog
