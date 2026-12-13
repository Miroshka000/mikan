-- +goose Up
-- A session opened with a passkey or with a linked account (GitHub, Telegram) goes with it:
-- deleting the passkey or unlinking the account ends the sessions it opened, which would
-- otherwise keep the device it was used on in the panel for days. NULL: the session was
-- opened with the password. One opened before this migration is not tied to anything.
ALTER TABLE sessions ADD COLUMN passkey_id BIGINT REFERENCES admin_passkeys(id) ON DELETE CASCADE;
ALTER TABLE sessions ADD COLUMN identity_id BIGINT REFERENCES admin_identities(id) ON DELETE CASCADE;
CREATE INDEX sessions_passkey ON sessions (passkey_id) WHERE passkey_id IS NOT NULL;
CREATE INDEX sessions_identity ON sessions (identity_id) WHERE identity_id IS NOT NULL;

-- +goose Down
DROP INDEX sessions_identity;
DROP INDEX sessions_passkey;
ALTER TABLE sessions DROP COLUMN identity_id;
ALTER TABLE sessions DROP COLUMN passkey_id;
