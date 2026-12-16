-- +goose Up
-- Addons of protocol 3 (.claude/design/addons-v3/spec-v3.md). The whole schema of the v3
-- release is this one file, so one transaction (§16.6): the later steps of the release extend
-- it rather than add 0106. It only adds tables; the tables of v1 and v2 stay as they are and
-- step 10 moves their data. Times are unix seconds. Tokens are never stored, only the hex
-- sha256 of the whole token, prefix included: a dump of the database lets no one in.

-- An installation (§2.2). iid keeps the host's id grammar; ref is publisher/name, and another
-- publisher key with the same ref is another installation (T9). publisher_fp is empty for an
-- unsigned one. protocol 1 or 2 marks an installation step 10 found stopped; only 3 runs.
CREATE TABLE addon_installs (
  iid          TEXT     PRIMARY KEY CHECK (iid ~ '^[a-z0-9-]{1,32}$'),
  ref          TEXT     NOT NULL CHECK (ref ~ '^[^/]+/[^/]+$'),
  publisher_fp TEXT     NOT NULL DEFAULT '',
  tier         TEXT     NOT NULL CHECK (tier IN ('core', 'official', 'verified', 'community', 'local')),
  protocol     SMALLINT NOT NULL CHECK (protocol IN (1, 2, 3)),
  version      TEXT     NOT NULL,
  digest       TEXT     NOT NULL,
  state        TEXT     NOT NULL CHECK (state IN ('running', 'stopped')),
  epoch        BIGINT   NOT NULL DEFAULT 0 CHECK (epoch >= 0),
  created_at   BIGINT   NOT NULL,
  updated_at   BIGINT   NOT NULL,
  UNIQUE (ref, publisher_fp)
);

-- What the admin approved for one build (§4.1, §4.9): read on every request, so a narrowed
-- or suspended grant holds from the next one. permissions is {scope: {objects, fields,
-- limits, lists}}: lists are the allowlist budgets (tariffs); segments {scope: predicate}.
-- The consent of step 5 writes it.
CREATE TABLE addon_grants_v3 (
  iid                  TEXT    PRIMARY KEY REFERENCES addon_installs(iid) ON DELETE CASCADE,
  rev                  BIGINT  NOT NULL CHECK (rev > 0),
  state                TEXT    NOT NULL CHECK (state IN ('active', 'suspended')),
  digest               TEXT    NOT NULL,
  permissions          JSONB   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(permissions) = 'object'),
  segments             JSONB   NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(segments) = 'object'),
  contacts_window_days INTEGER NOT NULL DEFAULT 30 CHECK (contacts_window_days BETWEEN 1 AND 365),
  approved_by          BIGINT  REFERENCES admins(id) ON DELETE SET NULL,
  approved_at          BIGINT  NOT NULL,
  dev_mode             BOOLEAN NOT NULL DEFAULT false
);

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

-- The answer of an action that happened under its Idempotency-Key (§6.7): a 2xx only, as a
-- refusal changed nothing and leaves its key free. The sweep goes by expires_at alone.
CREATE TABLE addon_idempotency (
  iid            TEXT    NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  key            TEXT    NOT NULL CHECK (key ~ '^[!-~]{1,255}$'),
  request_sha256 TEXT    NOT NULL CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
  status         INTEGER NOT NULL CHECK (status BETWEEN 200 AND 299),
  body           BYTEA   NOT NULL,
  created_at     BIGINT  NOT NULL,
  expires_at     BIGINT  NOT NULL CHECK (expires_at > created_at),
  PRIMARY KEY (iid, key)
);
CREATE INDEX addon_idempotency_expires ON addon_idempotency (expires_at);

-- Windowed budgets (§4.6), spent by a conditional write in the action's transaction. A
-- counter is its scope's: the limit is the grant's for that scope, so users:write spending its
-- changes_per_day leaves org:write's whole (budgets.yaml: each scope counts on its own).
CREATE TABLE addon_budget_use (
  iid          TEXT   NOT NULL REFERENCES addon_installs(iid) ON DELETE CASCADE,
  scope        TEXT   NOT NULL,
  budget       TEXT   NOT NULL,
  window_start BIGINT NOT NULL,
  used         BIGINT NOT NULL CHECK (used >= 0),
  PRIMARY KEY (iid, scope, budget, window_start)
);
CREATE INDEX addon_budget_use_window ON addon_budget_use (window_start);

-- +goose Down
DROP TABLE addon_budget_use;
DROP TABLE addon_idempotency;
DROP TABLE addon_account_refs;
DROP TABLE addon_contacts;
DROP TABLE addon_object_access;
DROP TABLE addon_interactions;
DROP TABLE addon_tokens;
DROP TABLE addon_grants_v3;
DROP TABLE addon_installs;
