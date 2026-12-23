-- +goose Up
-- Addons of protocol 3 (.claude/design/addons-v3/spec-v3.md). The whole schema of the v3
-- release is this one file, so one transaction (§16.6): the later steps of the release extend
-- it rather than add another. It only adds tables, an index of the journal and the order of
-- addon_kv's keys; the tables of v1 and v2 stay as they are and step 10 moves their data. Times
-- are unix seconds. Tokens are never stored, only the hex sha256 of the whole token, prefix
-- included: a dump of the database lets no one in.

-- The signed manifests installations are approved with, by the hex sha256 of their bytes, kept
-- as they came (§2.3, §3.2): what the admin approved is what the host runs. sig is the
-- publisher's ed25519 signature. Only the admin's own addon goes unsigned, and its ref is then
-- local/<name>: no publisher signs in the namespace local (§2.1). A signed version is one set of
-- bytes for good, as each publication has a version of its own (§3.2): other bytes of the same
-- (ref, key, version) are a swapped version and refused. So the sweep keeps a signed manifest
-- nothing refers to any more, for a rollback to its version (§2.7) to meet; it deletes an
-- unsigned one nothing refers to. publisher_fp is the one form of a key's fingerprint (§2.3):
-- SHA256: and the base64 of 32 bytes without padding, whose last character carries no bits
-- past the 256. revoked_keys[].fp of the catalog and the registry match it by the string, so a
-- fingerprint of another form (the hex groups of v2) would be one no revocation ever reaches.
CREATE TABLE addon_manifests (
  sha256       TEXT   PRIMARY KEY,
  body         BYTEA  NOT NULL CHECK (octet_length(body) <= 65536),
  sig          BYTEA  CHECK (octet_length(sig) = 64),
  ref          TEXT   NOT NULL CHECK (ref ~ '^[^/]+/[^/]+$'),
  version      TEXT   NOT NULL,
  publisher_fp TEXT   NOT NULL DEFAULT '',
  created_at   BIGINT NOT NULL,
  CONSTRAINT addon_manifests_sha256 CHECK (sha256 = encode(sha256(body), 'hex')),
  CONSTRAINT addon_manifests_publisher_fp CHECK (publisher_fp = '' OR publisher_fp ~ '^SHA256:[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]$'),
  CONSTRAINT addon_manifests_signed CHECK ((sig IS NULL) = (publisher_fp = '')),
  CONSTRAINT addon_manifests_unsigned CHECK ((publisher_fp = '') = (ref ~ '^local/'))
);
CREATE UNIQUE INDEX addon_manifests_signed_version ON addon_manifests (ref, publisher_fp, version) WHERE publisher_fp <> '';
CREATE INDEX addon_manifests_unsigned ON addon_manifests (sha256) WHERE publisher_fp = '';

-- An installation (§2.2). iid keeps the host's id grammar; ref is publisher/name, and another
-- publisher key with the same ref is another installation (T9). protocol 1 or 2 marks an
-- installation step 10 found stopped, with the source and the key it had (§16.6); only 3 runs,
-- the manifest it was approved with. Of 3 the source gives the tier, never the manifest
-- (§2.5): the catalog official, the registry community (verified from phase 4), a source the
-- admin added community, the admin's own addon local; and a local one of local/<name> alone
-- has no publisher's key (publisher_fp ''). state is §11.4's, for the admin and the host: what
-- an installation may do is its grant's alone; degraded the panel works out from the health
-- and never stores. source_id is the source an admin added, which a removed installation lets
-- go of: installing the pair again names its source anew. handle_key is the key of its handles,
-- acc_… of accounts (§4.7) and adm_… of who opens its pages (§8.6), 32 random bytes made with
-- the first handle. A removed installation keeps its row, the key and its KV 30 days (§9.4), for
-- the same pair (ref, publisher_fp) to take back; then the sweep deletes them. alerts_out: the admin
-- lets its alerts (addon_alerts) into his alert channels too. publisher_fp has
-- the manifests' one form of a fingerprint, of protocol 1 and 2 as well: step 10 writes a key of
-- v2 in it, never its hex. former_fps are the keys this very installation belonged to before, each
-- added as a rotation moved it along (§2.6): it goes back to a version one of them signed, and to
-- none of another publisher's with the same ref. repo_id and owner_id are GitHub's numbers of the
-- author's repository and of its owner, by the doc of the registry the installation began with (§2.4): a
-- name of a repository is free again once it is given up, a number is not. By them the data of a stopped
-- one go to its version of v3, or of one to the author's new key (§16.7, §2.6); NULL is not known, which
-- proves nothing.
CREATE TABLE addon_installs (
  iid             TEXT     PRIMARY KEY CHECK (iid ~ '^[a-z0-9-]{1,32}$'),
  ref             TEXT     NOT NULL CHECK (ref ~ '^[^/]+/[^/]+$'),
  publisher_fp    TEXT     NOT NULL DEFAULT '',
  tier            TEXT     NOT NULL CHECK (tier IN ('core', 'official', 'verified', 'community', 'local')),
  protocol        SMALLINT NOT NULL CHECK (protocol IN (1, 2, 3)),
  version         TEXT     NOT NULL,
  digest          TEXT     NOT NULL,
  manifest_sha256 TEXT     REFERENCES addon_manifests(sha256),
  source_kind     TEXT     NOT NULL CHECK (source_kind IN ('catalog', 'registry', 'source', 'local')),
  source_id       BIGINT   REFERENCES addon_sources(id) ON DELETE SET NULL,
  repo_id         BIGINT   CHECK (repo_id > 0),
  owner_id        BIGINT   CHECK (owner_id > 0),
  state           TEXT     NOT NULL CHECK (state IN ('pending_consent', 'installing', 'running', 'suspended', 'stopped',
                             'crashloop', 'revoked', 'outdated', 'removed')),
  state_reason    TEXT     NOT NULL DEFAULT '',
  handle_key      BYTEA    CHECK (octet_length(handle_key) = 32),
  alerts_out      BOOLEAN  NOT NULL DEFAULT TRUE,
  -- What the admin left the addon of the budget of the same name (§4.6); NULL: all its tier gives.
  egress_mib_per_day INTEGER CHECK (egress_mib_per_day >= 0),
  former_fps      TEXT[]   NOT NULL DEFAULT '{}',
  created_at      BIGINT   NOT NULL,
  updated_at      BIGINT   NOT NULL,
  removed_at      BIGINT,
  UNIQUE (ref, publisher_fp),
  CONSTRAINT addon_installs_publisher_fp CHECK (publisher_fp = '' OR publisher_fp ~ '^SHA256:[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]$'),
  -- Deleting a source sets source_id NULL, which this refuses while the installation lives.
  CONSTRAINT addon_installs_source CHECK (CASE WHEN source_kind = 'source' THEN source_id IS NOT NULL OR state = 'removed'
    ELSE source_id IS NULL END),
  CONSTRAINT addon_installs_repo CHECK (source_kind = 'registry' OR (repo_id IS NULL AND owner_id IS NULL)),
  CONSTRAINT addon_installs_manifest CHECK (protocol <> 3 OR manifest_sha256 IS NOT NULL),
  CONSTRAINT addon_installs_removed CHECK ((state = 'removed') = (removed_at IS NOT NULL)),
  CONSTRAINT addon_installs_unsigned CHECK (protocol <> 3 OR (publisher_fp = '') = (source_kind = 'local' AND ref ~ '^local/')),
  CONSTRAINT addon_installs_tier CHECK (protocol <> 3 OR CASE source_kind WHEN 'catalog' THEN tier = 'official'
    WHEN 'registry' THEN tier IN ('community', 'verified') WHEN 'source' THEN tier = 'community' WHEN 'local' THEN tier = 'local' END),
  -- getmikan/* is the catalog's alone (§2.1), and the catalog has nothing else (§2.4): one from
  -- anywhere else would take the iid of an official addon, which payments and providers' webhooks
  -- reach it by (§2.2).
  CONSTRAINT addon_installs_official CHECK (protocol <> 3 OR (ref ~ '^getmikan/') = (source_kind = 'catalog'))
);
CREATE INDEX addon_installs_manifest ON addon_installs (manifest_sha256);
CREATE INDEX addon_installs_source ON addon_installs (source_id) WHERE source_id IS NOT NULL;
CREATE INDEX addon_installs_removed ON addon_installs (removed_at) WHERE removed_at IS NOT NULL;

-- What the admin approved for one build, by its digest (§4.1, §4.9): read on every request,
-- so a narrowed or suspended grant holds from the next one, and a build that tells no digest
-- is no grant's. The slot current is the build the installation runs; next, an update's build
-- the host has not started yet, which its handshake makes current (§11.5): until then the
-- build that runs keeps its own grant. permissions is {scope: {objects, fields, limits, lists,
-- ranges}}: lists are the allowlist budgets (tariffs), ranges the range ones (price bounds by
-- currency). segments is {scope: predicate}, and no predicate is empty: a list left empty
-- narrows nothing (§4.1), so an empty predicate would open every subscription.
-- denied_optional, inactive and events are what the handshake tells of the grant (§12.2);
-- ui_bundle is the sha256 the manifest names for the bundle of its pages. payment_provider says
-- that the manifest makes the build a payment adapter (§8.14), read from it at the approval: the
-- installation has the payments lane by it. dev_until ends a
-- grant approved in the owner's developer mode (§2.8). approved_epoch is the epoch the host ran
-- the installation in at the approval, by the panel's memory of the host, 0 when it held none:
-- where the host does not say which manifest it runs, an update of the very image that runs takes
-- over at a handshake of a later epoch alone, never at the token's renewal of the process before
-- it, so it is approved only while the panel knows the epoch, never in the gap from a restart of
-- the panel to the host's report (§11.5). A host that numbers the epochs anew lowers it. approval
-- is how the grant came about: an admin approved it in a window of consent, the panel installed the
-- official bot by itself, or step 10 took the grant over from v2 (§16.7). An admin who widens one
-- of the last two approves it.
-- asked_rev is the rev the host is asked to run the build under, NULL for rev itself: an edit of the
-- scopes takes a new rev, and asks nothing new of the host, which tries a build once a rev.
CREATE TABLE addon_grants_v3 (
  iid                  TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  slot                 TEXT    NOT NULL CHECK (slot IN ('current', 'next')),
  rev                  BIGINT  NOT NULL CHECK (rev > 0),
  asked_rev            BIGINT  CHECK (asked_rev BETWEEN 1 AND rev),
  state                TEXT    NOT NULL CHECK (state IN ('active', 'suspended')),
  suspend_reason       TEXT    NOT NULL DEFAULT '' CHECK (suspend_reason IN ('', 'admin', 'emergency_stop', 'revoked',
                                 'key_revoked', 'outdated', 'dev_mode')),
  suspended_at         BIGINT,
  suspended_by         BIGINT  REFERENCES admins(id) ON DELETE SET NULL,
  digest               TEXT    NOT NULL CHECK (digest <> ''),
  manifest_sha256      TEXT    NOT NULL REFERENCES addon_manifests(sha256),
  consent_sha256       TEXT    NOT NULL CHECK (consent_sha256 ~ '^[0-9a-f]{64}$'),
  permissions          JSONB   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(permissions) = 'object'),
  segments             JSONB   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(segments) = 'object'),
  contacts_window_days INTEGER NOT NULL DEFAULT 30 CHECK (contacts_window_days BETWEEN 1 AND 365),
  denied_optional      TEXT[]  NOT NULL DEFAULT '{}',
  inactive             JSONB   NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(inactive) = 'array'),
  events               TEXT[]  NOT NULL DEFAULT '{}',
  ui_bundle            TEXT    NOT NULL DEFAULT '' CHECK (ui_bundle = '' OR ui_bundle ~ '^sha256:[0-9a-f]{64}$'),
  payment_provider     BOOLEAN NOT NULL DEFAULT FALSE,
  approval             TEXT    NOT NULL DEFAULT 'admin' CHECK (approval IN ('admin', 'auto_install', 'migrated')),
  approved_by          BIGINT  REFERENCES admins(id) ON DELETE SET NULL,
  approved_at          BIGINT  NOT NULL,
  approved_epoch       BIGINT  NOT NULL DEFAULT 0 CHECK (approved_epoch >= 0),
  dev_until            BIGINT,
  PRIMARY KEY (iid, slot),
  CONSTRAINT addon_grants_v3_suspension CHECK ((state = 'suspended') = (suspend_reason <> '')),
  CONSTRAINT addon_grants_v3_suspended_at CHECK ((state = 'suspended') = (suspended_at IS NOT NULL)),
  CONSTRAINT addon_grants_v3_suspended_by CHECK (state = 'suspended' OR suspended_by IS NULL),
  -- A predicate is an object of the lists of v3auth.Segment by their very names, each a list
  -- and annotations an object, and one of them holds something. encoding/json takes a key in
  -- any case, ſ for s as well, and null for no list: a "Tariffs" or a null beside a list would
  -- leave Go an empty predicate where this saw one that narrows. Built-in functions only: a
  -- dump that came with a function of its own is refused at restore (cli.checkDump), and the
  -- panel makes its own after the tables (store.Routines). No path can fail on a value of
  -- another type, so the order of the three does not matter.
  CONSTRAINT addon_grants_v3_segment_not_empty CHECK (
    NOT jsonb_path_exists(segments, '$.*.type() ? (@ != "object")')
    AND NOT jsonb_path_exists(segments, '$.* ? (@.type() == "object").keyvalue() ? (!(@.value.type() == "array"
      && @.key like_regex "^(tariffs|groups|folders|tags|states)$" || @.value.type() == "object" && @.key == "annotations"))')
    AND NOT jsonb_path_exists(segments, '$.* ? (!(exists(@.tariffs[*]) || exists(@.groups[*]) || exists(@.folders[*])
      || exists(@.tags[*]) || exists(@.states[*]) || exists(@.annotations.*)))'))
);
CREATE INDEX addon_grants_v3_manifest ON addon_grants_v3 (manifest_sha256);

-- Session tokens mat_ (§5.1): at most two live per installation and epoch, so the index
-- leads with them; the cascade of an installation uses it too. seq is the order they were
-- issued in, which created_at in seconds cannot tell within one second. The sweep takes a
-- token an hour after its end by expires_at: those of past epochs nothing else pushes out.
CREATE TABLE addon_tokens (
  hash       TEXT   PRIMARY KEY CHECK (hash ~ '^[0-9a-f]{64}$'),
  seq        BIGINT GENERATED ALWAYS AS IDENTITY,
  iid        TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  epoch      BIGINT NOT NULL,
  digest     TEXT   NOT NULL,
  addr       TEXT   NOT NULL,
  created_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL
);
CREATE INDEX addon_tokens_iid_epoch ON addon_tokens (iid, epoch, seq);
CREATE INDEX addon_tokens_expires ON addon_tokens (expires_at);

-- Interactions itx_ (§4.7): an inbox item of the subscriber, by its hash. Step 7 writes them.
CREATE TABLE addon_interactions (
  hash       TEXT   PRIMARY KEY CHECK (hash ~ '^[0-9a-f]{64}$'),
  iid        TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  account    TEXT   NOT NULL,
  tg_id      BIGINT NOT NULL,
  source     TEXT   NOT NULL CHECK (source IN ('bot', 'mini_app', 'identity', 'notice')),
  created_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL
);
CREATE INDEX addon_interactions_iid ON addon_interactions (iid, expires_at);

-- Why an object is open to an installation (§4.7). An object it created (own) has no end;
-- interaction and slot do. Kept here rather than as created_by_iid on every table of objects:
-- one primary key serves every resource and a list filters by one join.
CREATE TABLE addon_object_access (
  iid        TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  kind       TEXT   NOT NULL,
  object_id  TEXT   NOT NULL,
  source     TEXT   NOT NULL CHECK (source IN ('interaction', 'slot', 'own')),
  expires_at BIGINT,
  PRIMARY KEY (iid, kind, object_id, source),
  CHECK ((source = 'own') = (expires_at IS NULL))
);
CREATE INDEX addon_object_access_expires ON addon_object_access (expires_at) WHERE expires_at IS NOT NULL;

-- The accounts that wrote to an installation's addon (§4.7): the contacts selector looks
-- within the grant's window by last_at.
CREATE TABLE addon_contacts (
  iid      TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  tg_id    BIGINT NOT NULL,
  first_at BIGINT NOT NULL,
  last_at  BIGINT NOT NULL CHECK (last_at >= first_at),
  PRIMARY KEY (iid, tg_id)
);

-- An installation's account handles acc_… back to the Telegram id (§4.7): two addons cannot
-- match accounts by their handles, and only the panel turns one into the other.
CREATE TABLE addon_account_refs (
  iid   TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  ref   TEXT   NOT NULL,
  tg_id BIGINT NOT NULL,
  PRIMARY KEY (iid, ref),
  UNIQUE (iid, tg_id)
);

-- What an installation wrote of its own on subscriptions (users:annotate, §4.3), 20 keys on each at
-- most. In a segment the key is x.<ns>.<key>, ns the publisher's of its ref, and a segment goes by the
-- annotations of its own installation alone. The rows of a removed one wait its 30 days with the KV (§9.4).
CREATE TABLE addon_annotations (
  iid        TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key        TEXT   NOT NULL CHECK (key ~ '^[a-z0-9_]{1,32}$'),
  value      TEXT   NOT NULL CHECK (octet_length(value) <= 256),
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (iid, user_id, key)
);
CREATE INDEX addon_annotations_user ON addon_annotations (user_id);

-- The feed of events (migration 0027) as the events lane reads it (§7.3, §12.3). subject_state
-- is what the subject of an event looked like as the event was written, in one transaction
-- with it (events.SubjectState): the subscription with its tariff, group, folder, tags and
-- state, or every subscription of the account when the event is an account's alone. A
-- permission of a segment goes by it: an event is judged by the moment it tells of, a
-- subscription deleted since included. NULL for an event of no subscriber, and for one of
-- before this migration: no segment takes it.
ALTER TABLE addon_events ADD COLUMN subject_state JSONB
  CHECK (subject_state IS NULL OR COALESCE(jsonb_typeof(subject_state->'subscriptions'), '') = 'array');

-- Whom an event is for: one installation alone (the outcome of a transfer it asked for, §8.5), or
-- NULL for every reader of the feed. Only the events lane of that installation reads such an event:
-- the feed of protocol 2 and the admin's webhooks pass it over.
ALTER TABLE addon_events ADD COLUMN iid TEXT REFERENCES addon_installs(iid) ON DELETE CASCADE;
CREATE INDEX addon_events_iid ON addon_events (iid) WHERE iid IS NOT NULL;

-- How far the feed is pruned: pruned_upto is the id of the newest event the housekeeping
-- deleted. An installation whose cursor stands below it may have lost events it had not read,
-- and its lane tells it so (gap); the feed alone cannot, as an emit that repeats a dedupe_key
-- burns an id and leaves a hole like a pruned event's. One row, moved by the statement that
-- prunes.
CREATE TABLE addon_feed_state (
  id          SMALLINT PRIMARY KEY CHECK (id = 1),
  pruned_upto BIGINT   NOT NULL CHECK (pruned_upto >= 0)
);
INSERT INTO addon_feed_state (id, pruned_upto) SELECT 1, COALESCE(min(id) - 1, 0) FROM addon_events;

-- How far each installation has read the feed (§7.3, §12.3). Everything up to acked_id it has
-- handled or was never its own, and every look starts there; it only moves forward, never
-- below floor_id, the end of the feed as its grant began. delivered_id is as far as a look has
-- given or passed over events, and an ack goes no further. A batch is out under one lease, kept
-- by its hex sha256: an ack up to lease_upto, the id of the batch's last item, ends it, and
-- leased_at, when it went out, bounds its extensions. A batch whose lease ran out comes again,
-- from acked_id. earlier is what the grant gave of the feed each time it came to give more, for
-- the events the installation had not read by then: [{"upto": the end of the feed as the grant
-- changed, "rights": v3auth.EventRights}], oldest first. An event up to upto goes by these rights
-- as well as by those of now, so what the admin gives opens nothing written before he gave it.
CREATE TABLE addon_event_cursors (
  iid              TEXT   PRIMARY KEY REFERENCES addon_installs(iid) ON DELETE CASCADE,
  floor_id         BIGINT NOT NULL CHECK (floor_id >= 0),
  acked_id         BIGINT NOT NULL,
  delivered_id     BIGINT NOT NULL,
  earlier          JSONB  NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(earlier) = 'array'),
  lease            TEXT   CHECK (lease ~ '^[0-9a-f]{64}$'),
  lease_upto       BIGINT,
  leased_at        BIGINT,
  lease_expires_at BIGINT,
  updated_at       BIGINT NOT NULL,
  CONSTRAINT addon_event_cursors_acked CHECK (acked_id >= floor_id),
  CONSTRAINT addon_event_cursors_delivered CHECK (delivered_id >= acked_id),
  CONSTRAINT addon_event_cursors_lease CHECK (num_nonnulls(lease, lease_upto, leased_at, lease_expires_at) IN (0, 4)),
  CONSTRAINT addon_event_cursors_lease_upto CHECK (lease_upto > acked_id AND lease_upto <= delivered_id),
  CONSTRAINT addon_event_cursors_lease_expires CHECK (lease_expires_at > leased_at)
);

-- The events an installation got, kept while its grant has a permission that acts on an
-- event's object (the selector event, §4.1): scope is the events.*:read it got the event by.
-- An action named by evt:<event id>:0 opens the object of such an event alone. A row lives as
-- long as the event is in the feed, seven days, and goes with it by the index on event_id.
CREATE TABLE addon_event_deliveries (
  iid      TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  event_id BIGINT NOT NULL REFERENCES addon_events(id) ON DELETE CASCADE,
  scope    TEXT   NOT NULL,
  at       BIGINT NOT NULL,
  PRIMARY KEY (iid, event_id)
);
CREATE INDEX addon_event_deliveries_event ON addon_event_deliveries (event_id);

-- The answer of an action that happened under its Idempotency-Key (§6.7): a 2xx only, as a
-- refusal changed nothing and leaves its key free. The row is written in the action's own
-- transaction with status 0, the action happened and its answer is not kept (yet): a retry then
-- learns that rather than runs the action again. The sweep goes by expires_at alone.
CREATE TABLE addon_idempotency (
  iid            TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  key            TEXT    NOT NULL CHECK (key ~ '^[!-~]{1,255}$'),
  request_sha256 TEXT    NOT NULL CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
  status         INTEGER NOT NULL CHECK (status = 0 OR status BETWEEN 200 AND 299),
  body           BYTEA   NOT NULL,
  created_at     BIGINT  NOT NULL,
  expires_at     BIGINT  NOT NULL CHECK (expires_at > created_at),
  PRIMARY KEY (iid, key)
);
CREATE INDEX addon_idempotency_expires ON addon_idempotency (expires_at);

-- Windowed budgets (§4.6), spent by a conditional write in the action's transaction. A
-- counter is its scope's: the limit is the grant's for that scope, so users:write spending its
-- changes_per_day leaves org:write's whole (budgets.yaml: each scope counts on its own).
-- notified_at is when the admin was told that the window is used up, once a window.
CREATE TABLE addon_budget_use (
  iid          TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  scope        TEXT   NOT NULL,
  budget       TEXT   NOT NULL,
  window_start BIGINT NOT NULL,
  used         BIGINT NOT NULL CHECK (used >= 0),
  notified_at  BIGINT,
  PRIMARY KEY (iid, scope, budget, window_start)
);
CREATE INDEX addon_budget_use_window ON addon_budget_use (window_start);

-- What the panel knows of an installation's process (§12.2, §12.4, §12.5). What it has still
-- to tell the addon, so that a restart of the panel forgets none of it (§12.3): the rev of the
-- grant the addon has seen (a newer one is grant.changed for it), the rev of the settings saved
-- that it was not told of, 0 for none (settings.changed), and the version its data are of from
-- the first update on: while another version runs, the addon has yet to move them
-- (lifecycle.migrate), with how often that failed and the code of the last failure. And what the
-- admin's card shows: the last handshake with its epoch, the SDK, the features agreed and the
-- lanes given, what the addon reported of itself in that epoch (status, code, message by
-- language), the outcome of the last check with its problems, and the code of the last refusal.
CREATE TABLE addon_runtime (
  iid              TEXT    PRIMARY KEY REFERENCES addon_installs(iid) ON DELETE CASCADE,
  grant_rev_seen   BIGINT  NOT NULL DEFAULT 0 CHECK (grant_rev_seen >= 0),
  -- The newest rev a handshake has told, taken in by the addon or not: the journal has a line of each.
  grant_rev_told   BIGINT  NOT NULL DEFAULT 0 CHECK (grant_rev_told >= 0),
  settings_rev_due BIGINT  NOT NULL DEFAULT 0 CHECK (settings_rev_due >= 0),
  migrate_from     TEXT    NOT NULL DEFAULT '',
  migrate_failures INTEGER NOT NULL DEFAULT 0 CHECK (migrate_failures >= 0),
  migrate_code     TEXT    NOT NULL DEFAULT '',
  last_session_at  BIGINT  NOT NULL DEFAULT 0,
  session_epoch    BIGINT  NOT NULL DEFAULT 0,
  sdk              TEXT    NOT NULL DEFAULT '',
  features         TEXT[]  NOT NULL DEFAULT '{}',
  lanes            TEXT[]  NOT NULL DEFAULT '{}',
  reported_status  TEXT    NOT NULL DEFAULT '' CHECK (reported_status IN ('', 'ok', 'degraded')),
  reported_code    TEXT    NOT NULL DEFAULT '',
  reported_message JSONB   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(reported_message) = 'object'),
  reported_at      BIGINT  NOT NULL DEFAULT 0,
  -- The changes of the report since noted_from: the journal has the first few of an hour, and the
  -- next line after them counts the rest.
  noted_from       BIGINT  NOT NULL DEFAULT 0,
  noted_changes    INTEGER NOT NULL DEFAULT 0 CHECK (noted_changes >= 0),
  check_status     TEXT    NOT NULL DEFAULT '' CHECK (check_status IN ('', 'ok', 'warn', 'fail')),
  check_problems   JSONB   NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(check_problems) = 'array'),
  check_at         BIGINT  NOT NULL DEFAULT 0,
  refused_code     TEXT    NOT NULL DEFAULT '',
  refused_at       BIGINT  NOT NULL DEFAULT 0,
  -- The id of the host's mark of a stop (§4.9) that the state and the grant already tell of. The
  -- host makes marks by itself too, as mikan addon stop on the server does, and keeps those of
  -- before a restore: a start takes a mark off only once the panel has taken it in, never one the
  -- state knows nothing of.
  host_stop_seen   TEXT    NOT NULL DEFAULT '',
  -- The last build the host did not bring up (§11.5): its version, why, by the host's own code or
  -- one of errors.yaml and its line beside it, and when the panel took that in. The host forgets
  -- it once it is asked not to run the build, which comes right after, so the admin reads it here.
  failed_version   TEXT    NOT NULL DEFAULT '',
  failed_code      TEXT    NOT NULL DEFAULT '',
  failed_error     TEXT    NOT NULL DEFAULT '',
  failed_at        BIGINT  NOT NULL DEFAULT 0
);

-- The bundles of the addons' pages (§8.6): what an installation uploaded, by the sha256 of
-- the body the manifest names (sha256:<hex>), with its count of files and their bytes
-- unpacked. The files lie on disk in data/panel/addons/v3/ui, each by the hex sha256 of its
-- contents: a name of the archive is a key here and never reaches the file system. A bundle
-- is whole only with every file of it on disk: a copy of the database alone, such as the one
-- in Telegram, has the index without the files, and the handshake asks for the bundle again
-- (ui_bundle.have). The sweep drops a bundle no slot of its installation's grant names any
-- more, and an hour after its last write a file no bundle refers to.
CREATE TABLE addon_ui_bundles (
  iid        TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  bundle     TEXT    NOT NULL CHECK (bundle ~ '^sha256:[0-9a-f]{64}$'),
  files      INTEGER NOT NULL CHECK (files > 0),
  bytes      BIGINT  NOT NULL CHECK (bytes >= 0),
  created_at BIGINT  NOT NULL,
  PRIMARY KEY (iid, bundle)
);

-- The files of a bundle by their path in it. blob is the hex sha256 of the contents, the
-- file's name on disk: the sweep of the files finds by its index whether a bundle refers to
-- one.
CREATE TABLE addon_ui_files (
  iid          TEXT NOT NULL,
  bundle       TEXT NOT NULL,
  path         TEXT NOT NULL CHECK (path <> ''),
  blob         TEXT NOT NULL CHECK (blob ~ '^[0-9a-f]{64}$'),
  content_type TEXT NOT NULL CHECK (content_type <> ''),
  PRIMARY KEY (iid, bundle, path),
  FOREIGN KEY (iid, bundle) REFERENCES addon_ui_bundles(iid, bundle) ON DELETE CASCADE
);
CREATE INDEX addon_ui_files_blob ON addon_ui_files (blob);

-- The secrets an admin entered for an installation (§9.3), by the names of its manifest: each
-- encrypted with AES-256-GCM under the panel's master key, which is a file of the server and
-- never in the database. So a dump, the copy in Telegram included, holds ciphertext alone.
-- key_id is a hash of that key: by it a panel with another one tells a value it has no key for
-- from a damaged one, and asks for it again. Each value has a nonce of its own, and the
-- installation and the name are bound to it as additional data: a row moved to another of
-- either does not decrypt. A ciphertext is the value, 1 to 8192 bytes, and its tag of 16 bytes.
-- Where a value goes, how, and whether the addon sees it the manifest of the build that runs says.
-- terms are those the admin entered the value for or agreed to since (spec.SecretTerms): a build that
-- does more with it has none. By default a secret goes nowhere. The sweep drops a secret no manifest
-- of its installation declares.
CREATE TABLE addon_secrets (
  iid        TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  name       TEXT   NOT NULL CHECK (name ~ '^[a-z][a-z0-9_]{0,63}$'),
  key_id     TEXT   NOT NULL CHECK (key_id ~ '^[0-9a-f]{16}$'),
  nonce      BYTEA  NOT NULL CHECK (octet_length(nonce) = 12),
  ciphertext BYTEA  NOT NULL CHECK (octet_length(ciphertext) BETWEEN 17 AND 8208),
  terms      TEXT   NOT NULL DEFAULT '{}',
  set_at     BIGINT NOT NULL,
  set_by     BIGINT REFERENCES admins(id) ON DELETE SET NULL,
  PRIMARY KEY (iid, name)
);
CREATE INDEX addon_secrets_key_id ON addon_secrets (key_id);

-- The owner's developer mode of an admin (§2.8): on since enabled_at, when the admin turned it on
-- or extended it last by his password and a code of 2FA, until until, 7 days later at most. A row
-- past until is a mode that is over, and the housekeeping deletes it; the admin who turns the
-- mode or his 2FA off deletes it at once. A grant approved in the mode has the admin in
-- approved_by and the mode's end in dev_until: what ends the mode suspends those grants in the
-- same transaction, and finds the ones past their end by the index.
CREATE TABLE addon_dev_mode (
  admin_id   BIGINT PRIMARY KEY REFERENCES admins(id) ON DELETE CASCADE,
  enabled_at BIGINT NOT NULL,
  until      BIGINT NOT NULL,
  CONSTRAINT addon_dev_mode_term CHECK (until > enabled_at AND until - enabled_at <= 604800)
);
CREATE INDEX addon_grants_v3_dev_until ON addon_grants_v3 (dev_until) WHERE dev_until IS NOT NULL;

-- What an installation asked the admin for (§4.8): an optional scope of its manifest he did not
-- give, asked at most once in 7 days, and his answer; never stops the asking. A row is the last
-- request for the scope. why is what the addon said of it, by language, clean enough to be shown.
-- Whether the installation holds the scope is its grant's to say, not the answer's.
CREATE TABLE addon_grant_requests (
  iid          TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  scope        TEXT   NOT NULL CHECK (scope <> ''),
  why          JSONB  NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(why) = 'object'),
  requested_at BIGINT NOT NULL,
  answer       TEXT   NOT NULL DEFAULT 'pending' CHECK (answer IN ('pending', 'granted', 'denied', 'never')),
  answered_at  BIGINT,
  answered_by  BIGINT REFERENCES admins(id) ON DELETE SET NULL,
  PRIMARY KEY (iid, scope),
  CONSTRAINT addon_grant_requests_answered_at CHECK ((answer = 'pending') = (answered_at IS NULL)),
  CONSTRAINT addon_grant_requests_answered_by CHECK (answer <> 'pending' OR answered_by IS NULL)
);

-- What the admin saved in the form of an installation (§3.3, §12.5), a row an installation: values
-- are by the field of the form and never hold a secret (§9.3), and rev counts the saves, which
-- settings.changed tells the addon by. The hosts the values open (x-mikan-egress, x-mikan-links) the
-- admin approved with them: a save that opens one the installation did not have raises the grant in
-- the same transaction, and grant_rev is the rev of the grant in force once the save was done.
-- verified is what came of configure before the save: the addon took the values (ok), said nothing
-- of them (unchecked), or had problems with them, which the admin saved them over (forced) and
-- which are kept. A form changes with the version: the values one no longer takes stay here, and
-- neither the addon nor the admin reads them. enabled is a payment adapter's alone: the admin offers
-- it to the subscribers (§8.14). A save of the form leaves it as it is.
CREATE TABLE addon_settings_v3 (
  iid        TEXT   PRIMARY KEY REFERENCES addon_installs(iid) ON DELETE CASCADE,
  rev        BIGINT NOT NULL CHECK (rev > 0),
  values     JSONB  NOT NULL CHECK (jsonb_typeof(values) = 'object'),
  grant_rev  BIGINT NOT NULL CHECK (grant_rev > 0),
  verified   TEXT   NOT NULL CHECK (verified IN ('ok', 'unchecked', 'forced')),
  problems   JSONB  NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(problems) = 'array'),
  enabled    BOOLEAN NOT NULL DEFAULT false,
  updated_by BIGINT REFERENCES admins(id) ON DELETE SET NULL,
  updated_at BIGINT NOT NULL,
  CONSTRAINT addon_settings_v3_forced CHECK (verified = 'forced' OR problems = '[]')
);

-- The pictures with a subscription's QR code the panel sent for the bot's holder (§8.3): the addon
-- gets one without its file_id and file_unique_id, and may not send or fetch it. A row a size of
-- the picture: Telegram gives a file many ids and one unique_id, the same in a forward. file_sha256
-- is the hex sha256 of the id the panel got: what a call names is looked up by it.
CREATE TABLE addon_panel_media (
  unique_id   TEXT   PRIMARY KEY,
  file_sha256 TEXT   NOT NULL,
  user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at  BIGINT NOT NULL
);
CREATE INDEX addon_panel_media_file ON addon_panel_media (file_sha256);
CREATE INDEX addon_panel_media_user ON addon_panel_media (user_id);

-- The buffer of the bot's updates (migration 0028) by the installation that holds the bot (§8.2).
-- A row without holder_iid came while no addon of protocol 3 held it: its body is as Telegram sent
-- it and kind is empty. The body of a held one is as the addon may see it. link is what came of
-- the subscriber's code or address of a subscription ({result, user}), tg_id his account;
-- delivered_at is when the holder first got the update: its interaction lives by it.
ALTER TABLE addon_updates
  ADD COLUMN holder_iid   TEXT REFERENCES addon_installs(iid) ON DELETE CASCADE,
  ADD COLUMN tg_id        BIGINT,
  ADD COLUMN kind         TEXT NOT NULL DEFAULT '',
  ADD COLUMN link         JSONB,
  ADD COLUMN delivered_at BIGINT,
  ADD CONSTRAINT addon_updates_kind CHECK (kind IN ('', 'message', 'callback_query')),
  ADD CONSTRAINT addon_updates_held CHECK (
    (holder_iid IS NULL AND kind = '' AND tg_id IS NULL) OR (holder_iid IS NOT NULL AND kind <> '' AND tg_id IS NOT NULL));
CREATE INDEX addon_updates_holder ON addon_updates (holder_iid, update_id);

-- The bot's messages an installation may name in its calls (§8.2): its own and those the panel
-- gave it in updates. The ids of the picture are an incoming one's alone: the screenshot of a
-- transfer is taken by them, not by what the addon says. thread_id is the topic of a forum its own
-- one was sent to, 0 for none: once the topic is taken back, the message is closed with it.
CREATE TABLE addon_bot_messages (
  iid            TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  chat_id        BIGINT NOT NULL,
  message_id     BIGINT NOT NULL,
  thread_id      BIGINT NOT NULL DEFAULT 0,
  kind           TEXT   NOT NULL CHECK (kind IN ('own', 'incoming')),
  file_id        TEXT,
  file_unique_id TEXT,
  at             BIGINT NOT NULL,
  PRIMARY KEY (iid, chat_id, message_id),
  CHECK ((file_id IS NULL) = (file_unique_id IS NULL)),
  CHECK (file_id IS NULL OR kind = 'incoming')
);
CREATE INDEX addon_bot_messages_at ON addon_bot_messages (kind, at);

-- Which account came first with a code that links a subscription (§8.2): the code is that one's
-- alone until its term ends, which until is not before. The code is kept as the hex sha256 of its
-- bytes.
CREATE TABLE tg_link_uses (
  code_sha256 TEXT   PRIMARY KEY,
  tg_id       BIGINT NOT NULL,
  until       BIGINT NOT NULL
);
CREATE INDEX tg_link_uses_until ON tg_link_uses (until);

-- What installations did as the bot (§6.9), a row an hour for each kind: messages sent, edited and
-- deleted, and the calls refused, by the code (refused:<code>) or by the status of a refusal in
-- Telegram's words (refused:<status>). The panel counts in memory and writes once a minute
-- (holder.Uses). A row lives 180 days, as the journal, or as long as the installation's own.
CREATE TABLE addon_bot_use (
  iid  TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  hour BIGINT NOT NULL CHECK (hour % 3600 = 0),
  kind TEXT   NOT NULL CHECK (kind IN ('sent', 'edited', 'deleted') OR kind LIKE 'refused:_%'),
  n    BIGINT NOT NULL CHECK (n > 0),
  PRIMARY KEY (iid, hour, kind)
);
CREATE INDEX addon_bot_use_hour ON addon_bot_use (hour);

-- What the panel asks a subscriber with buttons of its own (§8.5), a row while it is open: may the
-- subscription go to the account to_tg_id (transfer), is it to be taken off chat_id (unlink), may the
-- balance pay for request (balance_invoice). chat_id is who is asked, iid the installation that asked
-- for it, NULL for the panel itself, to which another account sent a code or the address. The nonce of
-- the buttons is kept as its hex sha256. message_id is the message with them, NULL until Telegram took it.
CREATE TABLE addon_questions (
  id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  nonce_sha256 TEXT   NOT NULL UNIQUE CHECK (nonce_sha256 ~ '^[0-9a-f]{64}$'),
  kind         TEXT   NOT NULL CHECK (kind IN ('transfer', 'unlink', 'balance_invoice')),
  iid          TEXT   REFERENCES addon_installs(iid) ON DELETE CASCADE,
  user_id      BIGINT REFERENCES users(id) ON DELETE CASCADE,
  chat_id      BIGINT NOT NULL,
  to_tg_id     BIGINT,
  message_id   BIGINT,
  request      JSONB  NOT NULL DEFAULT '{}',
  created_at   BIGINT NOT NULL,
  expires_at   BIGINT NOT NULL,
  CONSTRAINT addon_questions_to CHECK ((kind = 'transfer') = (to_tg_id IS NOT NULL)),
  CONSTRAINT addon_questions_user CHECK (user_id IS NOT NULL OR kind = 'balance_invoice')
);
CREATE UNIQUE INDEX addon_questions_open ON addon_questions (user_id, kind) WHERE user_id IS NOT NULL;
-- An account is asked of its balance about one purchase at a time, a new subscription among them.
CREATE UNIQUE INDEX addon_questions_balance ON addon_questions (chat_id) WHERE kind = 'balance_invoice';
CREATE INDEX addon_questions_iid ON addon_questions (iid) WHERE iid IS NOT NULL;
CREATE INDEX addon_questions_expires ON addon_questions (expires_at);

-- The accounts the owner of a subscription did not let have it: until then the panel does not ask him
-- about that account again.
CREATE TABLE addon_refusals (
  user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  tg_id   BIGINT NOT NULL,
  until   BIGINT NOT NULL,
  PRIMARY KEY (user_id, tg_id)
);
CREATE INDEX addon_refusals_until ON addon_refusals (until);

-- The picture of the transfer a top-up was submitted with, by the id Telegram gives the file and that
-- a forwarded copy keeps; '' for one the bot of protocol 2 submitted, which does not tell it. A picture
-- is good for one top-up of the whole panel, and after a refusal for another of the same account.
ALTER TABLE topups ADD COLUMN photo_unique_id TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX topups_photo_once ON topups (photo_unique_id) WHERE photo_unique_id <> '' AND status IN ('pending', 'approved');
CREATE INDEX topups_photo ON topups (photo_unique_id) WHERE photo_unique_id <> '';

-- The groups and channels the admin granted to installations for bot:chats (§8.9), where the bot's
-- holder may post. thread_id is the topic of a forum, 0 for the whole chat. type, title, username
-- (without @, '' for a chat without a public name) and members (NULL when Telegram did not say) are
-- what Telegram told of it as the admin granted it. A chat the admin takes back is deleted. One the
-- bot cannot post to any more is taken back by the panel: it stays, closed, with revoked_at and why
-- (revoke_reason), for the admin to see.
CREATE TABLE addon_chat_grants (
  iid           TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  chat_id       BIGINT  NOT NULL CHECK (chat_id < 0),
  thread_id     BIGINT  NOT NULL DEFAULT 0 CHECK (thread_id >= 0),
  type          TEXT    NOT NULL CHECK (type IN ('group', 'supergroup', 'channel')),
  title         TEXT    NOT NULL,
  username      TEXT    NOT NULL DEFAULT '',
  members       BIGINT,
  granted_by    BIGINT  REFERENCES admins(id) ON DELETE SET NULL,
  granted_at    BIGINT  NOT NULL,
  revoked_at    BIGINT,
  revoke_reason TEXT    NOT NULL DEFAULT '' CHECK (revoke_reason IN ('', 'migrated', 'bot_not_member', 'bot_cannot_post')),
  PRIMARY KEY (iid, chat_id, thread_id),
  CHECK ((revoked_at IS NULL) = (revoke_reason = ''))
);

-- What addons read of personal data, and what the panel refused them (§6.9): a row an hour. A read is
-- of a scope (what) by a selector (detail, '' of a scope without them): calls is how many answers and
-- batches of events held personal data or a subscription's link, objects how many objects in them did.
-- A refusal is a code of errors.yaml or a status (what) of an operation (detail). All of them come from
-- the contract and none from the addon, and an hour of an installation names a bounded number of refusals:
-- those past it have the operation other. The panel counts in memory and writes once a minute
-- (activity.Recorder). A row lives as one of addon_bot_use does.
CREATE TABLE addon_activity (
  iid     TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  hour    BIGINT NOT NULL CHECK (hour % 3600 = 0),
  kind    TEXT   NOT NULL CHECK (kind IN ('read', 'refused')),
  what    TEXT   NOT NULL CHECK (what <> ''),
  detail  TEXT   NOT NULL,
  calls   BIGINT NOT NULL CHECK (calls > 0),
  objects BIGINT NOT NULL CHECK (objects >= 0),
  PRIMARY KEY (iid, hour, kind, what, detail)
);
CREATE INDEX addon_activity_hour ON addon_activity (hour);

-- What addons sent out, and what of it was refused (§6.9, §10.4): a row an hour for each host,
-- port and result (ok, or why it did not go through) of an installation, by its way out: the
-- egress proxy or net/fetch (kind). conns counts the connections, up and down their bytes from
-- the addon and to it, with_secret the requests of net/fetch that carried a secret. The path and
-- the parameters of a request are in no column. An addon names what it likes, so an hour of an
-- installation has a bounded number of rows (egresslog.Store): what comes past them is summed up
-- under the mask that let the host through, or under other, which has no port (0). The bytes of
-- a day count against egress_mib_per_day in addon_budget_use, in two rows with one limit: the
-- odometer of the proxy (scope egress) and what net/fetch spent (scope net/fetch). A row lives 30
-- days, one of an installation removed since too: what an addon did is asked after it is gone.
CREATE TABLE addon_egress_log (
  iid         TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  hour        BIGINT  NOT NULL CHECK (hour % 3600 = 0),
  host        TEXT    NOT NULL CHECK (host <> ''),
  port        INTEGER NOT NULL CHECK (port BETWEEN 0 AND 65535),
  kind        TEXT    NOT NULL CHECK (kind IN ('proxy', 'fetch')),
  result      TEXT    NOT NULL CHECK (result <> ''),
  conns       BIGINT  NOT NULL CHECK (conns >= 0),
  up          BIGINT  NOT NULL CHECK (up >= 0),
  down        BIGINT  NOT NULL CHECK (down >= 0),
  with_secret BIGINT  NOT NULL CHECK (with_secret >= 0),
  PRIMARY KEY (iid, hour, host, port, kind, result)
);
CREATE INDEX addon_egress_log_hour ON addon_egress_log (hour);

-- The files of the egress proxy's spool the panel has taken in, by name: no two files ever have
-- the same. A name is written in the transaction that writes what the file holds, so a file the
-- panel meets again, as it stopped before it removed it, counts nothing twice. A name goes a
-- day after its file was last seen.
CREATE TABLE addon_egress_files (
  name TEXT   PRIMARY KEY,
  at   BIGINT NOT NULL
);
CREATE INDEX addon_egress_files_at ON addon_egress_files (at);

-- Why the panel turned a webhook of the admin off by itself: it went to the address of an addon of
-- v1 or v2 the update stopped, disabled_iid, which another program may take by now (§16.5). '' of
-- one that is on or that the admin turned off.
ALTER TABLE webhook_endpoints
  ADD COLUMN disabled_reason TEXT NOT NULL DEFAULT '' CHECK (disabled_reason IN ('', 'addon_stopped')),
  ADD COLUMN disabled_iid    TEXT NOT NULL DEFAULT '';

-- The networks a key of the API is taken from (§10.5); none is any address.
ALTER TABLE api_keys ADD COLUMN allowed_cidrs TEXT[] NOT NULL DEFAULT '{}';

-- The moves of the addons of v1 and v2 to v3 (§16.5, step 10), a row a plan of the host. The columns
-- from id to holder are what plan.json says: the releases, why the host wrote it, how the admin
-- confirmed what stops, and who holds the bot from then on. webhooks are those of the admin the
-- panel turned off and could not look up, for the outcome he reads. adopted_at is when the panel
-- told the host that the installations are moved, finished_at when nothing was left to do (a run
-- without it goes on at the next start), dismissed_at when the admin closed the outcome.
CREATE TABLE addon_migration_runs (
  id           TEXT   PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
  release      TEXT   NOT NULL,
  from_release TEXT   NOT NULL DEFAULT '',
  basis        TEXT   NOT NULL CHECK (basis IN ('update', 'post_update', 'restore', 'request')),
  ack          TEXT   NOT NULL CHECK (ack IN ('none', 'terminal', 'flag')),
  holder       TEXT   NOT NULL CHECK (holder IN ('keep', 'official', 'none')),
  webhooks     JSONB  NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(webhooks) = 'array'),
  started_at   BIGINT NOT NULL,
  adopted_at   BIGINT,
  finished_at  BIGINT,
  dismissed_at BIGINT
);

-- What came of each addon of v1 and v2, by the id it had, which its installation keeps as the iid:
-- moved with its grant (moved) or waiting for the admin (pending_consent), stopped, not moved for
-- code (failed), or settings of an adapter that is long gone (leftover); then replaced by a version
-- of v3, or removed by the admin. No foreign key: a failed one and a leftover have no installation.
-- orphan is one the panel has data of and the host's plan does not name. The versions are before
-- and after, warnings what the admin has to hear, attempts how often it was tried, kv_scanned_at
-- when its KV was rid of the panel's credentials: no version of v3 reads the KV before (§16.6).
CREATE TABLE addon_migrations (
  iid           TEXT     PRIMARY KEY,
  run_id        TEXT     NOT NULL REFERENCES addon_migration_runs(id),
  outcome       TEXT     NOT NULL CHECK (outcome IN ('pending', 'moved', 'pending_consent', 'stopped', 'failed',
                           'leftover', 'replaced', 'removed')),
  code          TEXT     NOT NULL DEFAULT '',
  protocol      SMALLINT NOT NULL CHECK (protocol IN (1, 2)),
  orphan        BOOLEAN  NOT NULL DEFAULT false,
  from_version  TEXT     NOT NULL DEFAULT '',
  to_version    TEXT     NOT NULL DEFAULT '',
  warnings      JSONB    NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(warnings) = 'array'),
  attempts      INTEGER  NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  kv_scanned_at BIGINT,
  at            BIGINT   NOT NULL,
  CONSTRAINT addon_migrations_code CHECK ((outcome = 'failed') = (code <> ''))
);
CREATE INDEX addon_migrations_run ON addon_migrations (run_id);

-- The panel's credentials the data of the addons of v1 and v2 held (§16.6), a row for each kind
-- (credscan.Kind) and source, and for each key of the API: the KV or the settings of iid, or the
-- address the key was used from, which is no addon's (iid ''). Neither a value nor the name of a key
-- of the KV is here. A key of the API is told by what the list of keys shows of it, which stays when
-- the key is deleted; the unique key goes by its prefix, as two deleted keys have no api_key_id
-- both. decision is the admin's on a live key: pending until he revokes or keeps it, '' where there
-- is nothing to decide.
CREATE TABLE addon_found_credentials (
  id         BIGINT  GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  iid        TEXT    NOT NULL,
  source     TEXT    NOT NULL CHECK (source IN ('kv', 'settings', 'address')),
  kind       TEXT    NOT NULL,
  key_prefix TEXT    NOT NULL DEFAULT '',
  key_name   TEXT    NOT NULL DEFAULT '',
  key_scope  TEXT    NOT NULL DEFAULT '',
  api_key_id BIGINT  REFERENCES api_keys(id) ON DELETE SET NULL,
  count      INTEGER NOT NULL CHECK (count > 0),
  decision   TEXT    NOT NULL DEFAULT '' CHECK (decision IN ('', 'pending', 'revoked', 'kept')),
  decided_by BIGINT  REFERENCES admins(id) ON DELETE SET NULL,
  decided_at BIGINT,
  found_at   BIGINT  NOT NULL,
  UNIQUE (iid, source, kind, key_prefix)
);
CREATE INDEX addon_found_credentials_key ON addon_found_credentials (api_key_id) WHERE api_key_id IS NOT NULL;
CREATE INDEX addon_found_credentials_admin ON addon_found_credentials (decided_by) WHERE decided_by IS NOT NULL;

-- Where a subscription comes from (users.source): an addon may make one too.
ALTER TABLE users DROP CONSTRAINT users_source_check;
ALTER TABLE users ADD CONSTRAINT users_source_check CHECK (source IN ('admin', 'bot', 'trial', 'import', 'free', 'web', 'addon'));

-- The days an addon spent on the next tariff it set (§4.3), NULL for one the admin set: a term that ends
-- on a billing day is another one once the switch has moved, and gives no more than that.
ALTER TABLE user_next_tariffs ADD COLUMN granted_days BIGINT CHECK (granted_days > 0);

-- What a source of addons (migration 0029) is to protocol 3 (§2.4). format is 3 once the panel
-- has verified its index of protocol 3 and pinned key_v3, the key that signs it, in the form of
-- the documents (§2.3), which want.json hands to the host as it is; 2 until then. seq is that
-- of the newest index of key_v3 the panel has taken: none below it is, also after the files of
-- the data directory are lost, and another key counts anew. key stays the key of the source's
-- file of protocol 2, '' of an unsigned one and of a source that was added by its index of
-- protocol 3 and has no such file.
ALTER TABLE addon_sources
  ADD COLUMN format SMALLINT NOT NULL DEFAULT 2,
  ADD COLUMN key_v3 TEXT     NOT NULL DEFAULT '',
  ADD COLUMN seq    BIGINT   NOT NULL DEFAULT 0,
  ADD CONSTRAINT addon_sources_format CHECK (format IN (2, 3)),
  ADD CONSTRAINT addon_sources_key_v3 CHECK (key_v3 = '' OR key_v3 ~ '^ed25519:MCowBQYDK2VwAyEA[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'),
  ADD CONSTRAINT addon_sources_pinned CHECK ((format = 3) = (key_v3 <> '')),
  ADD CONSTRAINT addon_sources_seq CHECK (seq >= 0 AND (format = 3 OR seq = 0));

-- The installation in whose call a line of the journal was written (§6.9), for what an addon
-- did. No foreign key: the journal outlives the installation.
ALTER TABLE audit_log ADD COLUMN addon_iid TEXT;
CREATE INDEX audit_log_addon ON audit_log (addon_iid, id DESC) WHERE addon_iid IS NOT NULL;

-- What a field of the admin's own is to addons (§4.3, §9.1): public and pii ones open by
-- users.fields:read and users.fields:write, admin ones to none. The fields there are stay closed
-- until the admin opens them.
ALTER TABLE custom_fields ADD COLUMN class TEXT NOT NULL DEFAULT 'admin'
  CONSTRAINT custom_fields_class CHECK (class IN ('public', 'pii', 'admin'));

-- What addons tell the admin (§8.8, alerts:send), the last 200 of each installation: plain text of
-- the addon's, shown in the panel under the addon's name. waiting: it has yet to go to the admin's
-- alert channels, which take one message a minute from an installation (v3alerts), so what a stop of
-- the panel caught goes out after it. seen_at is when the admin saw it, NULL for unread.
CREATE TABLE addon_alerts (
  id      BIGINT  GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  iid     TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  level   TEXT    NOT NULL CHECK (level IN ('info', 'warn', 'error')),
  text    TEXT    NOT NULL CHECK (text <> ''),
  at      BIGINT  NOT NULL,
  waiting BOOLEAN NOT NULL,
  seen_at BIGINT
);
CREATE INDEX addon_alerts_iid ON addon_alerts (iid, id);
CREATE INDEX addon_alerts_waiting ON addon_alerts (iid) WHERE waiting;
CREATE INDEX addon_alerts_unread ON addon_alerts (iid) WHERE seen_at IS NULL;

-- The events of terms and traffic running out (package notices) are of every subscription from
-- this release on. Until now they were of those linked to an account that has not blocked the bot,
-- and of the kinds the admin has on. What the others have already come to is marked as told, so
-- that the update sends the admin's webhooks no volley of old news; what the release before would
-- have told in its next round is left for this one to tell.
INSERT INTO tg_notices (user_id, kind, period, sent_at)
SELECT d.user_id, d.kind, d.period, c.now
FROM (SELECT extract(epoch FROM now())::BIGINT AS now) c
CROSS JOIN LATERAL (
  SELECT u.id AS user_id, CASE WHEN u.expires_at <= c.now THEN 'expired' WHEN u.expires_at <= c.now + 86400 THEN 'expire_1d'
    ELSE 'expire_3d' END AS kind, u.expires_at AS period
  FROM users u WHERE u.expires_at > c.now - 3 * 86400 AND u.expires_at <= c.now + 3 * 86400
  UNION ALL
  SELECT u.id, CASE WHEN u.used_up + u.used_down >= u.traffic_limit THEN 'traffic_100' ELSE 'traffic_90' END, u.period_start
  FROM users u WHERE u.traffic_limit > 0 AND u.used_up + u.used_down >= u.traffic_limit - u.traffic_limit / 10
    AND NOT EXISTS (SELECT 1 FROM traffic_grants g WHERE g.user_id = u.id AND g.pool_id IS NULL AND g.remaining > 0
      AND (g.expires_at IS NULL OR g.expires_at > c.now))
) d
WHERE NOT EXISTS (SELECT 1 FROM user_starts s WHERE s.user_id = d.user_id)
  AND (NOT EXISTS (SELECT 1 FROM tg_links l LEFT JOIN tg_chats t ON t.tg_id = l.tg_id WHERE l.user_id = d.user_id AND COALESCE(t.blocked, 0) = 0)
    OR EXISTS (SELECT 1 FROM settings s WHERE s.key = 'tg_config'
      AND CASE WHEN s.value IS JSON OBJECT THEN s.value::JSON -> 'notify' ->> d.kind = 'false' ELSE false END))
ON CONFLICT DO NOTHING;

-- The same pictures on their way: a row is written before Telegram is asked and goes once the answer
-- told the ids. One whose answer was lost stays: the picture may be in the chat, and nothing knows
-- it by its ids.
CREATE TABLE addon_panel_media_sent (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  chat_id    BIGINT NOT NULL,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL
);
CREATE INDEX addon_panel_media_sent_chat ON addon_panel_media_sent (chat_id);
CREATE INDEX addon_panel_media_sent_user ON addon_panel_media_sent (user_id);

-- A list of the addons' store takes the keys under a prefix as a range of the primary key
-- (ListAddonValues), which only the order of bytes makes one: by the rules of a language a list
-- would read the whole namespace, however few keys the prefix has. The type stays the same, so
-- PostgreSQL makes the index anew and does not rewrite the table.
-- squawk-ignore changing-column-type
ALTER TABLE addon_kv ALTER COLUMN key TYPE TEXT COLLATE "C";

-- The journal without what addons did (ListAuditWithoutAddons): an addon may write a line with
-- each change it makes, and what the admins did is found past any number of those.
CREATE INDEX audit_log_not_addons ON audit_log (id) WHERE COALESCE(strpos(details, '"actor":"addon:'), 0) = 0;

-- +goose Down
-- IF EXISTS: the file grows in place until the release, and a database an earlier form of it
-- made goes down by this one before it comes up again.
DROP TABLE IF EXISTS addon_alerts;
ALTER TABLE custom_fields DROP COLUMN IF EXISTS class;
DROP INDEX IF EXISTS audit_log_addon;
ALTER TABLE audit_log DROP COLUMN IF EXISTS addon_iid;
DROP TABLE IF EXISTS addon_chat_grants;
DROP INDEX IF EXISTS topups_photo, topups_photo_once;
ALTER TABLE topups DROP COLUMN IF EXISTS photo_unique_id;
DROP TABLE IF EXISTS addon_refusals;
DROP TABLE IF EXISTS addon_questions;
DROP TABLE IF EXISTS tg_link_uses;
DROP TABLE IF EXISTS addon_activity;
DROP TABLE IF EXISTS addon_bot_use;
DROP TABLE IF EXISTS addon_bot_messages;
-- The updates an installation holds are as it may see them: the bot of protocol 2 must not take them for its own.
DELETE FROM addon_updates WHERE holder_iid IS NOT NULL;
ALTER TABLE addon_updates DROP COLUMN IF EXISTS holder_iid, DROP COLUMN IF EXISTS tg_id, DROP COLUMN IF EXISTS kind,
  DROP COLUMN IF EXISTS link, DROP COLUMN IF EXISTS delivered_at;
DROP TABLE IF EXISTS addon_panel_media;
DROP TABLE IF EXISTS addon_panel_media_sent;
DROP INDEX IF EXISTS audit_log_not_addons;
-- squawk-ignore changing-column-type
ALTER TABLE addon_kv ALTER COLUMN key TYPE TEXT COLLATE "default";
ALTER TABLE addon_sources DROP COLUMN IF EXISTS seq, DROP COLUMN IF EXISTS key_v3, DROP COLUMN IF EXISTS format;
DROP TABLE IF EXISTS addon_found_credentials;
DROP TABLE IF EXISTS addon_migrations;
DROP TABLE IF EXISTS addon_migration_runs;
ALTER TABLE api_keys DROP COLUMN IF EXISTS allowed_cidrs;
ALTER TABLE webhook_endpoints DROP COLUMN IF EXISTS disabled_iid, DROP COLUMN IF EXISTS disabled_reason;
DROP TABLE IF EXISTS addon_egress_files;
DROP TABLE IF EXISTS addon_egress_log;
DROP TABLE IF EXISTS addon_settings_v3;
DROP TABLE IF EXISTS addon_grant_requests;
DROP TABLE IF EXISTS addon_dev_mode;
DROP TABLE IF EXISTS addon_secrets;
DROP TABLE IF EXISTS addon_ui_files;
DROP TABLE IF EXISTS addon_ui_bundles;
DROP TABLE IF EXISTS addon_runtime;
DROP TABLE IF EXISTS addon_budget_use;
DROP TABLE IF EXISTS addon_idempotency;
DROP TABLE IF EXISTS addon_event_deliveries;
DROP TABLE IF EXISTS addon_event_cursors;
DROP TABLE IF EXISTS addon_feed_state;
-- Without the column an event for one installation would reach every reader.
DELETE FROM addon_events WHERE type IN ('account.transfer.confirmed', 'account.transfer.declined');
ALTER TABLE addon_events DROP COLUMN IF EXISTS iid, DROP COLUMN IF EXISTS subject_state;
ALTER TABLE user_next_tariffs DROP COLUMN IF EXISTS granted_days;
UPDATE users SET source = 'admin' WHERE source = 'addon';
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_source_check;
ALTER TABLE users ADD CONSTRAINT users_source_check CHECK (source IN ('admin', 'bot', 'trial', 'import', 'free', 'web'));
DROP TABLE IF EXISTS addon_annotations;
DROP TABLE IF EXISTS addon_account_refs;
DROP TABLE IF EXISTS addon_contacts;
DROP TABLE IF EXISTS addon_object_access;
DROP TABLE IF EXISTS addon_interactions;
DROP TABLE IF EXISTS addon_tokens;
DROP TABLE IF EXISTS addon_grants_v3;
DROP TABLE IF EXISTS addon_installs;
DROP TABLE IF EXISTS addon_manifests;
