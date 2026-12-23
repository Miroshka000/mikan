// Package egresspolicy makes the policy of egress of the addons of protocol v3 (spec §9.3, §10.4):
// what each installation may reach outside now, and what is closed to them all. The policy itself,
// its file and what it answers are egress.Policy's. Keeper gives it to both ways out: the egress
// proxy reads it from a file, and net/fetch asks Keeper.Policy.
//
// # Who is in it
//
// An installation is in the policy while it may go out, and in no other case:
//
//   - the host runs it: it is in v3store.HostTable with an address of its own and without a mark of a
//     stop. Two at one address are both left out, as the proxy could not tell them apart. A process of
//     the admin's has no address on the bridge and does not go through the proxy, so it is in the
//     policy in memory alone, for net/fetch;
//   - its state is installing, running (degraded is one) or pending_consent, when the build before the
//     update runs on;
//   - the slot of its grant for the very build the host runs is active and past no end of a developer
//     mode. That is the slot next as soon as the host runs an update, before its handshake.
//
// Its list is what that slot covers: egress of the manifest, the api_hosts of a payment adapter, and
// the hosts the admin entered in the fields of the settings with x-mikan-egress, the hosts of secrets
// that name such a field among them. A host of the settings is held once more to the rules of a save,
// as one that only the form of an update opens was not. One of Telegram's, the panel's or the nodes' is
// left out and the log says so.
//
// # When it is made
//
// The whole policy is made anew by one query for the grants of all installations, whatever their
// number, and one each for the budgets and the nodes: within a tenth of a second of a change of what
// the host runs or of a Wake, and every five seconds, as the budgets and what another process wrote
// give no signal. The file is written when the policy says something new. None is before the host has
// reported (HostTable.Loaded): an empty table after a restart of the panel would cut off every addon.
//
// A suspension does not wait for that: Drop writes the policy without the installation before it
// returns, and what is being made meanwhile of the database before the suspension does not bring it
// back.
package egresspolicy
