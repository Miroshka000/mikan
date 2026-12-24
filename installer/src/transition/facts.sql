-- What the move to addons v3 asks of the database of a panel from before it (facts.rs): one line of JSON,
-- {"schema", "settings": {key: value}, "versions": {id: version}, "repos": {id: repository}, "sourced": [id]}.
-- psql reads it from its stdin, so there is nothing in it but SQL. The Go test TestTransitionFacts runs it on
-- the schemas a server may come from.
SET default_transaction_read_only = on;
SET statement_timeout = '5s';

DO $$
DECLARE
  facts JSONB;
BEGIN
  facts := jsonb_build_object(
    'schema', (SELECT max(version_id) FROM goose_db_version WHERE is_applied),
    'settings', (SELECT coalesce(jsonb_object_agg(key, value), '{}') FROM settings
      WHERE key IN ('tg_enabled', 'addons.bot', 'addons.bot_auto')),
    'versions', (SELECT coalesce(jsonb_object_agg(addon_id, version), '{}') FROM addon_grants),
    'sourced', (SELECT coalesce(jsonb_agg(addon_id ORDER BY addon_id), '[]') FROM addon_origins),
    'repos', '{}'::JSONB);
  -- Schema 33 brought it, and a statement that is not reached is not looked into.
  IF to_regclass('addon_community') IS NOT NULL THEN
    facts := facts || jsonb_build_object('repos',
      (SELECT coalesce(jsonb_object_agg(addon_id, repo), '{}') FROM addon_community));
  END IF;
  PERFORM set_config('mikan.facts', facts::TEXT, false);
END $$;

-- No more than facts.rs takes, whatever is in the tables.
SELECT left(current_setting('mikan.facts'), 65537);
