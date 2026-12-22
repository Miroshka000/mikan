// Package egresslog keeps what addons of protocol v3 send out: the journal the admin reads (spec
// §6.9, §10.4) and the day's budget egress_mib_per_day (§4.6). An addon has two ways out, and both
// come here:
//
//   - the egress proxy, a process without the database. It counts bytes itself and writes files
//     into a spool (egress.Journal), which Ingester takes in: Run, a worker of the panel's;
//   - net/fetch, which the panel carries out. A request takes the most it may cost from the day
//     before it goes out (Store.Reserve) and is settled by what it carried once it is over
//     (Store.Settle); one that is refused only stands in the journal (Store.RecordFetch).
//
// # The journal
//
// A row of addon_egress_log is what an installation did in an hour with one host, port and result by
// one way out. It holds neither the path nor the parameters of a request. An addon can make up any
// number of names, so an hour of an installation has egress.JournalHostsPerHour rows of names; the
// counts that come past them are kept under the mask that let the host through, else under other.
// What did not go through has half of those rows at most: names that lead nowhere cannot push the
// hosts an addon did reach out of the journal. Two writers at once may take the hour a row or two
// over its bound: that bounds the table and is no promise.
//
// The proxy reads what addons send, so nothing of the spool is taken on its word: egress.ReadSpool
// checks each line, rows of no installation are dropped, and every sum has an end.
//
// # The budget
//
// One limit bounds two counters, rows of addon_budget_use with a scope each: egress is the odometer
// of the proxy, the highest reading of the day, and net/fetch what the panel's requests took. The
// proxy adds its own count to what the panel spent (egress.Budget), which Store.Budgets gives the
// policy; net/fetch is held to the sum of both rows. The proxy knows a tunnel's bytes only once they
// have passed, so a day may go over its limit by what passed before the two heard of each other.
package egresslog
