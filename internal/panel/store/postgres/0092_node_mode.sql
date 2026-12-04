-- +goose Up
-- Node operating mode (#282):
--   auto   - default connections are created on install / node creation and when switching back
--   manual - node starts without default connections, with schema-driven forms per type
--   expert - node starts without default connections, with extended schema and options
ALTER TABLE nodes ADD COLUMN mode TEXT NOT NULL DEFAULT 'auto'
  CHECK (mode IN ('auto', 'manual', 'expert'));

-- Existing installations upgrading to this migration keep their setup as completed; fresh
-- installs run migrate before bootstrap creates the first admin, so they get the wizard
-- unless bootstrap receives --node-mode explicitly.
INSERT INTO settings (key, value)
  SELECT 'node_mode_wizard_done', 'true'
  WHERE EXISTS (SELECT 1 FROM admins)
  ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM settings WHERE key = 'node_mode_wizard_done';
ALTER TABLE nodes DROP COLUMN mode;
