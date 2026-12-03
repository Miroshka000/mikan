package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Routine is a function or a trigger of the panel's schema, named as pg_restore --list names
// it: a function with its arguments ("sub_conn_bump()"), a trigger by its table and name.
type Routine struct {
	Kind  string // "FUNCTION" or "TRIGGER"
	Table string // the trigger's table; "" for a function
	Name  string
}

// The routines keep sub_conn_version moving with every change of what the subscriptions'
// clients connect to (migration 0090 says what moves it and why). They are this binary's, not
// a migration's: migrateUp makes them after the migrations, the same for a new schema, an
// updated one and a restored one. A restore never takes them from its archive: pg_restore runs
// what an archive's entries say, and a backup that came from a chat or a download must not
// bring code along (cli.checkDump). So the functions are made anew each time, and a trigger
// that is missing is made: a trigger changed or gone needs a migration that drops it.
var routines = []struct {
	Routine
	create string
}{
	{Routine{"FUNCTION", "", "sub_conn_move()"}, `CREATE OR REPLACE FUNCTION sub_conn_move() RETURNS bigint LANGUAGE sql AS $$
  UPDATE sub_conn_version SET version = GREATEST(version + 1, (extract(epoch FROM clock_timestamp()) * 1000)::bigint)
  WHERE id = 1 RETURNING version
$$`},
	{Routine{"FUNCTION", "", "sub_conn_bump()"}, `CREATE OR REPLACE FUNCTION sub_conn_bump() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM sub_conn_move();
  RETURN NULL;
END
$$`},
	{Routine{"TRIGGER", "inbounds", "inbounds_conn_rows"}, `CREATE TRIGGER inbounds_conn_rows AFTER INSERT OR DELETE ON inbounds
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "inbounds", "inbounds_conn"}, `CREATE TRIGGER inbounds_conn AFTER UPDATE ON inbounds FOR EACH ROW
  WHEN (OLD.node_id IS DISTINCT FROM NEW.node_id OR OLD.port IS DISTINCT FROM NEW.port OR OLD.enabled IS DISTINCT FROM NEW.enabled
    OR OLD.preset IS DISTINCT FROM NEW.preset OR OLD.config IS DISTINCT FROM NEW.config OR OLD.pool_id IS DISTINCT FROM NEW.pool_id
    OR OLD.listen IS DISTINCT FROM NEW.listen)
  EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "inbound_hosts", "inbound_hosts_conn"}, `CREATE TRIGGER inbound_hosts_conn AFTER INSERT OR UPDATE OR DELETE ON inbound_hosts
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "nodes", "nodes_conn_rows"}, `CREATE TRIGGER nodes_conn_rows AFTER INSERT OR DELETE ON nodes
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump()`},
	// Not cert_sha256: it pins the node's API for the panel, no client sees it.
	{Routine{"TRIGGER", "nodes", "nodes_conn"}, `CREATE TRIGGER nodes_conn AFTER UPDATE ON nodes FOR EACH ROW
  WHEN (OLD.address IS DISTINCT FROM NEW.address OR OLD.public_host IS DISTINCT FROM NEW.public_host OR OLD.domain IS DISTINCT FROM NEW.domain
    OR OLD.enabled IS DISTINCT FROM NEW.enabled OR OLD.sni_router IS DISTINCT FROM NEW.sni_router OR OLD.sni_by_key IS DISTINCT FROM NEW.sni_by_key)
  EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_group_hosts", "user_group_hosts_conn"}, `CREATE TRIGGER user_group_hosts_conn AFTER INSERT OR UPDATE OR DELETE ON user_group_hosts
  FOR EACH STATEMENT EXECUTE FUNCTION sub_conn_bump()`},
	// The panel's own address is its node's (subsrc.LoadConfig), and the TLS defaults are every
	// client's where an address says nothing of its own.
	{Routine{"TRIGGER", "settings", "settings_conn_new"}, `CREATE TRIGGER settings_conn_new AFTER INSERT ON settings FOR EACH ROW
  WHEN (NEW.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment'))
  EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "settings", "settings_conn"}, `CREATE TRIGGER settings_conn AFTER UPDATE ON settings FOR EACH ROW
  WHEN (NEW.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment') AND OLD.value IS DISTINCT FROM NEW.value)
  EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "settings", "settings_conn_gone"}, `CREATE TRIGGER settings_conn_gone AFTER DELETE ON settings FOR EACH ROW
  WHEN (OLD.key IN ('domain', 'public_host', 'client_fingerprint', 'tls_fragment'))
  EXECUTE FUNCTION sub_conn_bump()`},
}

// Routines are the functions and triggers the panel's schema has: a dump of the schema lists
// them, and a restore leaves them out of the archive (cli.checkDump).
func Routines() []Routine {
	out := make([]Routine, len(routines))
	for i, r := range routines {
		out[i] = r.Routine
	}
	return out
}

// installRoutines makes the routines in the current schema, in one transaction: no schema is
// left with some of them. Two openings of one schema at once take turns.
func installRoutines(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('mikan routines ' || current_schema()))"); err != nil {
		return err
	}
	have, err := schemaTriggers(ctx, tx)
	if err != nil {
		return err
	}
	for _, r := range routines {
		if r.Kind == "TRIGGER" && have[r.Table+"."+r.Name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, r.create); err != nil {
			return fmt.Errorf("PostgreSQL %s %s: %w", strings.ToLower(r.Kind), r.Name, err)
		}
	}
	return tx.Commit()
}

// schemaTriggers are the current schema's own triggers, by "table.name".
func schemaTriggers(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT c.relname, t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND NOT t.tgisinternal`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var table, name string
		if err := rows.Scan(&table, &name); err != nil {
			return nil, err
		}
		have[table+"."+name] = true
	}
	return have, rows.Err()
}
