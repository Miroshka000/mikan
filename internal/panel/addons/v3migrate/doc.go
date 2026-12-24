// Package v3migrate moves what the addons of protocols 1 and 2 left in the panel to addons v3 (spec
// §16.5, §16.6, §16.7).
//
// # Who moves
//
// Seven addons mikan builds itself go over with their data and their rights: OfficialOf tells one by
// its entry in the host's state. Any other stops, keeps its data and waits for the admin, who installs
// a version of v3 over it in a window of consent like any new addon's. Explain gives that window the
// rights of v2 beside what stands in their place.
//
// # What the panel and the host tell each other
//
// The host decides who goes over and who stops before the update has changed anything, and the admin
// confirms it. The panel learns of it by a file, plan.json (Plan, ReadPlan), beside which lie the signed
// documents that prove each official addon (ReadDocument). It tells that it is done, or that it needs a plan,
// by another, status.json (WriteStatus): only then does the host take the old containers away. The forms are
// of this one move, so they are not in the contract of the addons (spec/addons). installer/src/transition is
// the host's side, and the examples and cases of testdata/addons-v3/migrate/transition hold the two together.
//
// # How it goes
//
//	c, err := plan.Verify(dir, v3trust.Catalog(), now)  // what the documents prove; nothing is written
//	run, err := mover.Begin(ctx, c)                     // a row of addon_migrations for each addon
//	err = mover.Items(ctx, run)                         // each addon in a transaction of its own
//	err = mover.Holder(ctx, run)                        // what the admin said of the bot, once
//	over, err := mover.Finish(ctx, run)                 // after want.json, the mark and what goes on behind it
//
// The Runner carries it out while the panel runs. Between Holder and Finish it has want.json written, which v3host
// holds back until then (v3host.HostOptions.Held): the database may lack what the host runs. Then it writes
// the mark, and only behind it searches the KV of the addons that stopped and turns off the webhooks that went
// to them, as the ways of paying and the bot do not wait for either. It asks the host for a plan where the
// database has data of v1 or v2 and there is none, or the one there is does not hold, and has another try at
// what failed: by the same plan for a cause of this server, by a new one for what the plan is wrong in (here).
// Until each addon has had its turn nothing else is installed (Runner.Pending). Once nothing is left to do the
// plan is deleted: over a database restored from before the move it would bring old versions back. While
// something failed the plan stays and may be days old, so a version is held to what the panel has read of the
// catalog since as well (MoverDeps.Newer).
//
// The transaction of an addon that goes over writes all of it: the installation of protocol 3
// (v3install.Service.Adopt), its grant, its settings and secrets, its place in the feed and the version its
// data are of. It is so whole that an addon is either there with everything or as it was in v2, wherever the
// panel is cut off. What it has come to is in addon_migrations, and an addon with an outcome is not touched
// again: any step may be repeated, by two panels at once too. One that fails has the word for it (Code) and
// is tried again with the next run; it holds no other back.
//
// The panel has data of addons the plan does not name as well: a grant or a KV is of one that was taken off
// the host, and it stops like those of the plan (orphan); settings alone are an adapter's that is long gone,
// and wait for it (leftover). Mover.Traces tells of data no run has seen.
//
// # With what rights
//
// The move only narrows. The grant of v3 is, scope by scope,
//
//	what the manifest asks ∩ what the rights of v2 open ∩ the ceiling
//
// and Carry works it out. What a right opens is the table of scopes.go; tests hold it to the field v2
// of scopes.yaml, to the map of official/telegram.yaml and to the lines of §16.9.1. The ceiling of the
// bot is spec.OfficialBotCeiling. Two permissions of one scope never join into one, selectors of which
// neither covers the other give nothing, a budget is at most the default of its scope, and a list or a
// range nobody picks for the admin.
//
// A scope the addon does not work without that is not open just as it asks (Carried.Missing) holds the
// installation back until the admin approves it: half a right would let the addon run and fail.
//
// The table and the ceiling are of scopes alone. The hosts, the secrets and the contributions of a
// manifest had no right in v2, whose official addons ran in the network of the server.
//
// # The panel's credentials in the data
//
// Bots of v2 asked the admin for a key of the API and kept it in their KV, where the next version of
// the addon, of another author perhaps, would read it. So Scanner.Scan goes over the KV of each addon of
// v1 and v2 before any version of v3 may read it and puts a mark in place of every credential of the
// panel's (credscan.Redact). What it took out is counted in addon_found_credentials by kind, and a live key
// of the API waits there for the admin to revoke or keep it. Scanner.KeysByAddress adds the keys that were
// used from the server itself: an addon may have kept its key where no search finds it.
//
// # The settings of the payment adapters
//
// The panel kept what the admin set for an adapter of v1 as one setting, addon.<id>, the provider's keys in
// the open among it. AdapterSettings.Move takes it apart in the transaction that writes the installation:
// the keys are sealed (v3secrets), the rest goes into the form, the method stays on or off, and the setting
// is deleted last. Each value is held to the rules of the admin's own save, and one that breaks them is left
// out with a Warning rather than hold the others up. A key is let through though it looks like a token of the
// panel's: only one that is such a token stays behind, and is counted as above. An adapter that was removed
// in v1 left its setting too: installed from the catalog again, it finds it (v3install.Deps.Seed).
//
// # What the admin sees and does
//
// Desk is his side of it: the summary of all the runs together, his word on each key found, another try at
// what failed, and the end of an addon that has no version of v3. An addon that did not go over has no
// installation, so its card is made of its row here (Desk.Unmoved). The summary names a key by what the list
// of keys shows of it, and no value.
//
// # What goes with the package
//
// It is all of one use and leaves in the first release no server from before v3 updates to
// (.github/upgrade-from). With it goes what nobody else reads by then: the tables addon_grants,
// addon_cursors, addon_origins, addon_id_claims, addon_community and addon_grant_keys, the settings
// addon.<id> of the adapters nobody moved, and the tables of the move itself: addon_migration_runs,
// addon_migrations and addon_found_credentials.
package v3migrate
