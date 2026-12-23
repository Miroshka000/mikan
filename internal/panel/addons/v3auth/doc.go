// Package v3auth is who an addon of protocol v3 is to the panel and what it may reach: the
// principal of a request, the opaque tokens it comes with, the objects, idempotency keys and
// budgets its calls are checked and spent against, the projection of answers by field class
// and the RFC 9457 problems it is refused with (spec §4.1-§4.7, §5, §6, §9.1, §12.2, §15).
// What a call may do is decided by addonauth.Decide (sdk/addon-go/addonauth); this package
// feeds that decision and enforces what it cannot know: liveness, the object, the budget.
//
// # Tables
//
// All of them come in the one goose migration of the v3 release (§16.6: one file, one
// transaction), 0105_addons_v3.sql, which the later steps extend until the release. Times are
// unix seconds (bigint) as everywhere in the panel. Tokens are never stored: only the hex
// sha256 of the whole token, prefix included.
//
//	addon_manifests(sha256 text PK (hex of body), body bytea (64 KiB at most), sig bytea NULL
//	    (64 bytes; NULL with publisher_fp '' alone: an unsigned one, of local/<name> alone),
//	    ref, version, publisher_fp (SHA256: and the unpadded base64 of 32 bytes, or ''),
//	    created_at), UNIQUE (ref, publisher_fp, version) of signed ones, kept for good; INDEX of
//	    unsigned ones for the sweep                                             §2.1, §2.3, §3.2
//	addon_installs(iid text PK, ref, publisher_fp, tier, protocol smallint, version, digest,
//	    manifest_sha256 → addon_manifests (NULL for protocol 1 and 2 alone), source_kind
//	    'catalog'|'registry'|'source'|'local', source_id → addon_sources SET NULL (of a source
//	    alone; a removed one lets it go), repo_id, owner_id bigint NULL (GitHub's numbers, of
//	    the registry alone), state (the nine of §11.4 the panel stores: not
//	    degraded), state_reason, handle_key bytea NULL (32 bytes), former_fps text[] (the
//	    keys it belonged to before, as its publisher changed them), created_at, updated_at,
//	    removed_at (of a removed one alone), UNIQUE(ref, publisher_fp)). Protocol
//	    3 takes its tier from source_kind (catalog official, registry community or verified,
//	    source community, local local) and goes without a key as a local one of local/ alone.
//	                                                                     §2.2, §2.5, §11.4, §16.6
//	addon_grants_v3(iid → addon_installs ON DELETE CASCADE, slot 'current'|'next', rev bigint,
//	    state 'active'|'suspended', suspend_reason (of a suspended one alone), suspended_at,
//	    suspended_by → admins, digest, manifest_sha256 → addon_manifests, consent_sha256,
//	    permissions jsonb, segments jsonb (Segment's own keys, each a list or, annotations,
//	    an object; no empty predicate), contacts_window_days int,
//	    denied_optional text[], inactive jsonb, events text[], ui_bundle, payment_provider bool
//	    (the manifest's contributes.payment: ProvidesPayments), approval
//	    'admin'|'auto_install'|'migrated' (ApprovalKind), approved_by bigint
//	    NULL → admins, approved_at, dev_until bigint NULL, PK (iid, slot))      §4.1, §4.9, §11.5
//	addon_tokens(hash text PK, seq identity, iid → addon_installs ON DELETE CASCADE, epoch,
//	    digest, addr text, created_at, expires_at), INDEX (iid, epoch, seq),
//	    INDEX (expires_at) for the sweep                                                 §5.1
//	addon_interactions(hash text PK, iid, account text, tg_id bigint, source, created_at,
//	    expires_at), INDEX (iid, expires_at). Rows are written by step 7.              §4.7
//	addon_object_access(iid, kind, object_id text, source 'interaction'|'slot'|'own',
//	    expires_at bigint NULL (NULL for own), PK (iid, kind, object_id, source))        §4.7
//	addon_contacts(iid, tg_id bigint, first_at, last_at, PK (iid, tg_id))               §4.7
//	addon_account_refs(iid, ref text, tg_id bigint, PK (iid, ref), UNIQUE (iid, tg_id)) §4.7
//	addon_annotations(iid → addon_installs, user_id → users, both ON DELETE CASCADE, key,
//	    value text, updated_at, PK (iid, user_id, key)), INDEX (user_id)                  §4.3
//	addon_events.subject_state jsonb NULL (events.SubjectState), beside the events of migration
//	    0027                                                                              §7.3
//	addon_events.iid NULL → addon_installs ON DELETE CASCADE: the one installation an event is
//	    for (feed.EmitTo), NULL for every reader; INDEX (iid) of those                §7.5, §8.5
//	addon_feed_state(id = 1, pruned_upto: the newest event pruned)                        §7.3
//	addon_event_cursors(iid PK → addon_installs ON DELETE CASCADE, floor_id, acked_id,
//	    delivered_id, earlier jsonb ([{upto, rights}]: the EventRights the events up to upto go
//	    by besides those of the grant), lease text (hex sha256), lease_upto, leased_at,
//	    lease_expires_at (the four of a batch out alone), updated_at)              §7.3, §12.3
//	addon_event_deliveries(iid → addon_installs ON DELETE CASCADE, event_id → addon_events ON
//	    DELETE CASCADE, scope, at, PK (iid, event_id)), INDEX (event_id) for the cascade
//	                                                                                §4.1, §7.3
//	addon_idempotency(iid, key text (1-255 visible ASCII), request_sha256 text, status int
//	    (a 2xx, or 0 until the answer is kept), body bytea, created_at, expires_at,
//	    PK (iid, key)), INDEX (expires_at) for the sweep                                 §6.7
//	addon_egress_log(iid → addon_installs ON DELETE CASCADE, hour (when it starts), host, port int
//	    (0 for the row of many hosts), kind 'proxy'|'fetch', result, conns, up, down, with_secret,
//	    PK (iid, hour, host, port, kind, result)), INDEX (hour) for the sweep 30 days on: what
//	    addons sent out, written by egresslog.Store                                §6.9, §10.4
//	addon_egress_files(name PK, at), INDEX (at) for the sweep a day on: the files of the egress
//	    proxy taken in                                                                   §10.4
//	addon_budget_use(iid, scope text, budget text, window_start bigint, used bigint,
//	    PK (iid, scope, budget, window_start)), INDEX (window_start) for the sweep       §4.6
//	addon_runtime(iid PK → addon_installs ON DELETE CASCADE, grant_rev_seen, grant_rev_told, settings_rev_due,
//	    migrate_from, migrate_failures, migrate_code, last_session_at, session_epoch, sdk,
//	    features text[], lanes text[], reported_status ('' | 'ok' | 'degraded'),
//	    reported_code, reported_message jsonb, reported_at, check_status, check_problems
//	    jsonb, check_at, refused_code, refused_at: v3store.Runtimes writes it;
//	    host_stop_seen: the host's mark of a stop the states already tell of; failed_version,
//	    failed_code, failed_error, failed_at: the last build the host did not bring up:
//	    v3store.Grants writes these)                                    §4.9, §11.5, §12.2–§12.5
//	addon_ui_bundles(iid → addon_installs ON DELETE CASCADE, bundle (sha256:<hex> of the body
//	    uploaded), files int, bytes bigint, created_at, PK (iid, bundle))               §8.6
//	addon_ui_files(iid, bundle → addon_ui_bundles ON DELETE CASCADE, path (the archive's
//	    name, a key alone), blob (hex sha256 of the contents: the file's name on disk),
//	    content_type, PK (iid, bundle, path)), INDEX (blob) for the sweep of the files    §8.6
//	addon_secrets(iid → addon_installs ON DELETE CASCADE, name, key_id (16 hex), nonce bytea
//	    (12 bytes), ciphertext bytea (the value and its tag: 17 to 8208 bytes), set_at, set_by →
//	    admins SET NULL, PK (iid, name)), INDEX (key_id). v3secrets seals and opens them   §9.3
//	addon_dev_mode(admin_id PK → admins ON DELETE CASCADE, enabled_at, until (7 days after
//	    enabled_at at most)); INDEX (dev_until) of the grants approved in one, for its end  §2.8
//	addon_grant_requests(iid → addon_installs ON DELETE CASCADE, scope, why jsonb (by language),
//	    requested_at, answer 'pending'|'granted'|'denied'|'never', answered_at (of an answer
//	    alone), answered_by bigint NULL → admins, PK (iid, scope))                         §4.8
//	addon_settings_v3(iid PK → addon_installs ON DELETE CASCADE, rev, values jsonb (by the
//	    field of the form), grant_rev, verified 'ok'|'unchecked'|'forced', problems jsonb (of a
//	    forced one alone), enabled bool (a payment adapter the admin offers), updated_by bigint
//	    NULL → admins, updated_at): v3store.Settings writes it but for enabled,
//	    which is v3pay.SetEnabled's                                                    §3.3, §12.5
//
// v3store.Sweep, run by app.maintain every ten minutes, deletes what these tables keep past
// its term, a batch at a time: answers past expires_at, windows of budgets that ended over a
// day ago, tokens and interactions an hour after their end, objects an interaction or a slot
// opened, the bundles of pages no slot of a grant names, the secrets no manifest of their
// installation declares, installations removed 30 days ago with their KV (§9.4), unsigned
// manifests nothing refers to: a signed one stays, so a version keeps its bytes for good. A
// budget's counter is its scope's, as its limit is the grant's for the scope. The files of the
// bundles lie on disk (data/panel/addons/v3/ui), each by the sha256 of its contents, a name of
// the archive never on the file system: v3store.UIBundles writes them before the index and, by
// app.maintain too, deletes those no bundle refers to an hour after their last write.
//
// egress_mib_per_day alone is no scope's: its limit is the installation's, and the egress proxy and
// net/fetch count towards it in a row of addon_budget_use each (egresslog).
//
// Objects an installation created are rows of addon_object_access with source own rather than
// a created_by_iid column on every table of objects (§4.7 names the column): one index serves
// every resource, and a list filters by one join. The bootstrap mab_ and the bot token mbt_ are
// the host's: their sha256 lives in the host's state with the installation's epoch, address
// and running digest (§5.1), which InstallStore reads; the panel's tables have neither.
// v3store.HostTable holds that state in the panel's memory (app.Panel.AddonHost); v3host.Reader
// fills it from the host's files. The chats of granted are those the admin gave the
// installation (v3store.Chats).
//
// # Events
//
// The feed is the panel's own (internal/panel/events): an event is written in the transaction of
// the change it tells of, with what its subscriber looked like (subject_state). v3store.Feed
// gives it to an installation as EventCursors: in order, at least once, a batch at a time under
// one lease, from a cursor that starts at the end of the feed when the installation's grant
// first gives events (Grants) and that only moves forward. What passes is decided as the events
// are read, by the grant of that moment (EventFilter) and the state of that of the event. A grant
// that comes to give more gives it from the end of the feed on: what the installation had not read
// by then goes by the rights of before as well (EventRights, Principal.BoundBy), the subscribers
// and the fields alike. The inbox makes the envelope an addon sees of it (inbox.EventLane).
//
// A delivery opens nothing (И5): it writes no contact and no object. Of a grant with a permission
// that acts by the selector event the deliveries are kept, and EventStore then opens the subject
// of one to the action whose key names it. The accounts of events go by the installation's
// handles (AccountHandle, v3store.Handles), made with a key of its own.
//
// # Grants and states
//
// v3store.Grants is the one writer of addon_grants_v3 and of the states of protocol 3 (§4.8,
// §4.9, §11.4, §11.5): Approve writes a slot, Narrow and Raise a new form of the scopes (rev+1),
// Suspend and Resume by the reasons of grant_suspended (SuspendReason), the trust scanner's
// through SuspendBuilds for the builds its verdict names alone (Verdict), Stop and Start the
// admin's stop, Remove what §9.4 deletes at once. It keeps the owner's developer mode as well
// (§2.8): TurnOnDevMode, TurnOffDevMode and, by app.maintain, ExpireDevModes. A grant is approved
// in the mode only while its approver's is on, and the mode's end suspends the slots approved in
// it. What an addon asks for beyond its grant (§4.8) it keeps too: RequestScope, RefuseRequest and
// GrantRequest, a raise by what the manifest asks (OffersOf). Each runs in the caller's
// transaction with its line of the journal (audit.Write) and the drop of the tokens it ends,
// after the lock of the installation's row; what is outside the database, the policy of egress,
// the inbox, the requests in flight and the host, is told after the commit (Hooks, through
// Grants.AfterChange, AfterSuspend, AfterDevModeEnd and AfterStop), never inside it, and HostTable stays the
// host's to change. A suspension of the build in force stops the installation, and one of the
// approved update alone only has the host give the update up. What the host has done by itself comes in
// the same way (v3host.Reconciler): StartFailed for a build that did not come up, HostHalted for one it
// holds stopped and HostStopped for the emergency stop on the server, with AfterHalt after the commit.
//
// The handshake is Grants.Exchange in the transaction that issues the token (Handshake): it reads
// the installation anew under the lock, makes an update's slot next current when the host
// runs its build and an installing one running, and once it committed the host hears of it
// (HandshakeObserver). An update of the very image that runs is approved in the epoch HostTable
// holds, and refused (ErrHostUnknown) while a restart of the panel has emptied it. The bot token
// needs no handshake and goes by the slot the handshake of its epoch would take
// (Install.HandshakeGrant). v3store.PickIID gives a new installation its iid (§2.2) among those no
// installation and no addon of v1 or v2 holds.
//
// What the host is to run follows from the states and the grants alone, of every installation at
// once (v3store.Installs.Wanted): v3host.Host writes it down for the host, at the callers' word
// (Host) and by itself.
//
// Which build runs the host says by its image and its manifest (Install.RunsNext): an update of
// the manifest alone keeps the image, and one that did not start gives way to the build before.
// Where the host names no manifest the epoch tells: an update of the very image takes over in one
// past that of its approval, which a host that numbers the epochs anew brings along
// (Grants.FollowHostEpochs). An installation the host holds stopped by a mark of its own has no
// credential that opens anything, whatever its row says yet (Install.StoppedByHost).
//
// # The addon listener
//
// MIKAN_ADDONS_LISTEN (config.Config.AddonsListen: with a port, the gateway of the addons'
// bridge, inside MIKAN_ADDONS_SUBNET, or a loopback address; "" by default: off) starts an
// http.Server of its own in app.Serve (app/addon_listen.go), at the gateway and at 127.0.0.1 for the
// addons that run on the server itself. An address that cannot be taken, as the gateway before the
// host has made the bridge, is tried again and holds up nothing else. One address of a client gets
// egress.GatewayConnsPerAddress connections at once. It serves only /api/v1/ with the very
// http.Handler api.New returns and the Bot API of the bot's holder (addons/bot/proxy), refuses a
// request with Origin (403) or a Host other than one of its addresses (421), and marks the request's
// context by WithAddonListener. Off, nothing changes for the admin, mk_ keys or support. The listeners
// of addons/panelapi (v2) go with v2 in step 12.
//
// The Bot API is outside the middleware below: api.AddonGate.BotCaller takes the token in the path the
// same way, counted before the database, and Tokens.AuthenticateBot says whose it is. The main listener
// has no such path (404).
//
// An address of the bridge has none of the trust of a private network anywhere else in the
// panel (addons/v3net, §10.5): the main listener reads no X-Forwarded-For from it, and no
// webhook of the admin's goes to it, allow_local or not.
//
// # The branch in api.middleware
//
// The listener is read first, before public operations, the CSRF check and the cookie:
//
//   - On the addon listener the client address is the socket's alone; X-Forwarded-For is not
//     read (§5.2). Cookies are never read. "Bootstrap mab_…" is taken by create-addon-session
//     only; "Bearer mat_…" by operations whose mark has a scope or is addon-only, everything
//     else answers scope_never or scope_denied by Decide. mk_, ms_ or a session cookie answer
//     403 admin_credential_refused; no credential at all answers 401 unauthorized.
//   - On the main listener a token of an addon (mab_, mat_, mbt_) answers 401 wrong_listener
//     before any key lookup, and an addon-only operation answers wrong_listener to every
//     caller, the admin's session too. Nothing else changes: TestAccessDecisionsSnapshot keeps
//     its rows, as addon-only operations are left out of it.
//
// Before anything reads the database the host's state in memory (v3store.HostTable) tells who calls:
// an address of nobody's answers 401 (bootstrap_invalid to a handshake), and so does a mat_ from the
// address of an installation the host holds stopped. RateLimiter (Limiter, in memory) counts the call
// next, by the installation of the address; those from 127.0.0.1, which the admin's own processes
// share, count together, and each by its installation once the token has told it. A handshake counts
// by the installation of its bootstrap (InstallStore.BootstrapOwner). A call of the protocol itself,
// such as a poll of the inbox, and one the contract has for a read count in rps alone (rate of
// addon_api.yaml). The calls an update or a notice gives the bot's holder count in neither, and all its
// calls keep to HolderRPS (holder.Credits).
//
// After TokenService.Authenticate: Mikan-Interaction through TokenService.Interaction when the
// mark wants it, then ObjectResolver.Match for the mark's object, then addonauth.Decide. A call
// of many objects (a list, an order) under a grant without all is refused object_denied until the
// handlers filter their SQL by ObjectResolver.ListFilter. The principal goes into the context
// with WithPrincipal and the answer through Projector.Project, by ResponseSchema of the operation
// and the status.
//
// # A change
//
// A change is made once by its Idempotency-Key (api.addonIdempotent). Its handler opens the
// transaction itself and knows nothing of addons; the middleware goes with it as its companion
// (store.Companion, api.addonAction). Before the action, in a transaction of its own, a unit of
// each counter of the scope is spent (Principal.Scope). In the action's transaction go the key
// with status 0 (IdempotencyStore.Reserve), what the action spends of the budgets of its body and
// the objects it made, as the domain tells them (package action), and the line of the journal
// addon.call. After it the answer goes to the key (Finish) and what the handler tells h.audit to
// that line. So an action whose key is there has happened: the retry gets the answer, cut anew by
// the grant of then, or 409 idempotency_answer_lost, and nothing runs twice. An action taken back
// after its commit (action.Undone) frees the key and gives its units back.
//
// An operation of a body budget is closed until its handlers reckon it (api.addonReckons): one
// that tells nothing of what it spends does not commit. A change that nothing but the event of its
// key opens (selector event) answers 204 without a body, and every refusal of its handler the same
// 404 object_denied: the addon learns nothing of the object, the admin's journal has the reason.
//
// # sessionOf, audit, the session operation
//
// An addon gets no db.Session: sessionOf(ctx) is the zero session, AdminID 0, as the principal
// is the installation and not the admin who approved it (§6.1). Every operation a scope opens
// must work with AdminID 0 (the 190 places of step 3). h.audit takes the principal like
// apiKeyOf and supportActor: AdminID 0, Details["actor"] = Principal.Actor() ("addon:<iid>",
// audit.AddonActor), with addon_ref and addon_version beside it (§6.9). audit.Write keeps the
// installation of any line written in an addon's call in audit_log.addon_iid, the domain's own
// lines among them (action.AddonIID).
//
// POST /api/v1/addon/session (create-addon-session of spec/addons/addon_api.yaml) is
// registered in internal/panel/api like any operation, tag "addon". Its handler answers by
// Session, the token with the grant in force, and keeps the session in addon_runtime, or the code
// a known installation was refused with (HandshakeError). addonauth.Mark needs an AddonOnly flag
// from the generator so markForAddons takes an addon-only operation without a scope, and
// TestAddonOperationTableCoversRegisteredOps accepts a registered operation found in
// addon_api.yaml as well as in operations/.
package v3auth
