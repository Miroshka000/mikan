// Package inbox is the panel's side of the inbox of protocol v3 (spec §12.3, inbox.yaml): the
// lanes an addon takes its work from by long polls, and the items the panel puts into them.
// The panel never calls an addon (§12.1): a caller puts an item into a lane and waits, a poll
// of the addon takes it under a lease, and the addon answers the lease.
//
// # Lanes
//
// Dispatcher keeps the lanes of synchronous calls in memory, as the panel is one process:
// interactive (ui.rpc; the bot and routes come in phase 2), payments (the transport of
// payment.provider) and control (configure, check, stop, and what the panel derives from its
// database). A caller waits on its item with Call until the answer, the deadline, a revocation
// or its own context ends the wait. A lane the panel keeps in its database (events; jobs in
// phase 2) is a LaneSource: Poll takes from it after the lanes in memory, and Wake wakes its
// polls.
//
// An installation has the lanes something may come to it in by its grant (GrantedLanes), and the
// handshake tells it which: control always, interactive with pages of its own, payments as a
// payment adapter, events when it gets any. It need not poll another. One of these a caller waits
// in, left silent, makes it degraded (Healths).
//
// The numbers are the contract's, generated from inbox.yaml into addons/spec: the items a lane
// holds in flight (32 interactive, 16 payments, 1 control), the bounds of deadlines, the 8
// polls an installation may hold, the form of a lease and the order a poll fills its answer in
// (control, interactive, payments, events).
//
// # Leases and deadlines
//
// A lease is l_ and 128 random bits in hex, bound to the installation it went to: another
// installation's lease is as unknown as a made-up one (404 lease_unknown). An item lives from
// Call until its deadline. A taken item is in flight until it is answered or its deadline
// frees its place in the lane; the poll hands it out with what is left of its deadline then.
// An item no poll handed out by its deadline fails its caller with ErrUnavailable (503
// addon_unavailable), one handed out and left unanswered with ErrTimeout (504 addon_timeout).
// In memory only lifecycle.migrate of the control lane extends, up to 10 minutes from its
// delivery; the events lease is its source's to extend.
//
// What a process has in hand goes with it. The host runs one process of an installation at a time,
// each in an epoch of its own: an update, a rotation of the credentials and a start after a stop
// begin another. With its first poll the leases in memory of the one before end, ErrUnavailable to
// their callers, and so do its polls (meet). A container Docker started again is of the same epoch
// and changes nothing: an item it fell over ends at its deadline.
//
// # Liveness
//
// A lane of an installation is live while one of its polls is in progress and for 5 seconds
// after the last one ended (§12.4). Call refuses at once with ErrUnavailable when the lane is
// not live; otherwise the item waits for the next poll until its deadline, so the gap between
// two polls of an SDK fails nothing. A lane queues as many items as it holds in flight and
// refuses the next one at once, so callers the panel does not control, a frame's ui.rpc or a
// provider's webhook, cannot pile up in its memory. A hook alone never waits: it goes to a poll
// waiting now or fails at once, so the panel applies the hook's failure policy. Live tells the
// installation's health and billing whether the addon takes work. An installation with no poll,
// no item and no live lane is forgotten: at a revocation, as its last poll ends, or at the next
// Wake after the lanes that poll left live go idle.
//
// # Polls
//
// A poll serves the lanes it asks for that the panel knows and the grant gives; it skips the
// rest, so a narrowed grant or a newer SDK breaks no poll (§12.3, §14.2). What its lanes hold
// already goes to it at once, as the request's middleware read the credential, when that read
// is fresh: an addon may send the body long after the headers, so a read over a second old, or
// one of an installation whose access was revoked within the last minute, is done again before
// the poll serves any lane. After any wait the poll reads its credential again through
// Grantees, which is the token service (TokenGrantees): the token, its address and the grant as
// they are now, with the lanes they give, so no item leaves for an installation suspended or
// narrowed meanwhile (§4.9, §5.2). An item of a lane in memory wakes one poll of the lane, and
// Wake, news of a source, one poll of the lane in each installation; with nothing for it, a poll
// answers no items once its wait_ms is over.
//
// Revoke, which follows a suspension, a stop or a removal of the grant, fails the callers of
// the installation, drops its leases, ends the liveness of its lanes and wakes its polls: a
// woken poll hands out nothing and answers the refusal its credential gets now. Close, when the
// panel stops, ends every poll at once with no items and fails every caller, so the addon
// listener shuts down without waiting out the long polls. A poll reads its credential and looks
// at its sources with a context of its own, which Close ends, and Revoke for a poll that is not
// waiting: a read or a look that waits on the database does not hold the poll, which answers no
// items at once. A source is not asked for a poll that is over; what it gave one that ended
// while it looked comes again when its lease ends.
//
// # Events
//
// EventLane is the source of the events lane: the panel's feed through the grant of each
// installation. A look takes the next batch from v3auth.EventCursors, which keeps the cursors
// and the leases in the database, and makes each event the envelope of events.yaml: whom the
// contract names and the fields of the classes the grant gives. A gap comes first when the feed
// no longer has what the installation did not read. The holder of the bot gets bot.notice as well
// (§7.5), whose body the database's side makes (bot/notice): under the id of its event, beside it or
// without it when the grant does not give the event. A look goes through a part of the feed; with
// nothing in it and more to come it answers ErrLookAgain, and the poll goes on at once rather
// than wait. An ack moves the cursor (Dispatcher.Ack), and one of the whole batch wakes a poll of
// the installation for the next. FollowEvents wakes the polls of every installation as the panel
// writes events, many of them by one wake.
//
// # The control lane
//
// Control is the control lane as the panel uses it. What an admin waits for goes in by a call:
// Configure offers the values of the form before they are saved, Check asks how the addon does
// with them, Stop asks it to finish. What the panel tells an addon by itself, Run derives from
// the database: grant.changed from a rev of the grant past the one the addon has seen,
// settings.changed from a save it has not heard of, lifecycle.migrate from data of another
// version than the one that runs. None of it is kept as an item, so a restart of the panel loses
// none, and whoever changes a grant or saves settings sends nothing. Run looks every 5 seconds
// for what is due to the installations that poll the lane, gives each one item at a time and
// stores what came of it, again and again while the database does not take it; such an item yields
// its place in the queue to an admin's.
//
// An addon's words reach the admin through this lane and its report of itself: the panel takes
// them within the limits of inbox.yaml problems alone (422 problems_invalid with a pointer
// otherwise; the lease lives on for the right answer) and as plain text on one line.
//
// # Health
//
// Healths works out how installations do, from their polls and from addon_runtime (§12.4). One
// that runs is degraded when a lane its handshake gave takes no work, its last handshake is over
// 20 minutes old, its data were not moved after an update, its last check failed, it says so
// itself, or the host tells that its container keeps starting over or ran out of memory
// (HostHealth). Nothing of it is stored (§11.4). Since when it has not read the feed is told beside
// (UnreadSince) and makes nothing degraded: the events wait for it.
//
// There is no database and no HTTP here: the operations of the addon API and of the admin's are
// the API package's, and what the control lane, the health and the events lane keep is
// v3store's.
package inbox
