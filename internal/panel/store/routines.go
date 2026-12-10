package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"mikan/internal/panel/model"
)

// Routine is a function or a trigger of the panel's schema, named as pg_restore --list names
// it: a function with its arguments ("sub_conn_bump()"), a trigger by its table and name.
type Routine struct {
	Kind  string // "FUNCTION" or "TRIGGER"
	Table string // the trigger's table; "" for a function
	Name  string
}

// The routines keep sub_conn_version moving with every change of what the subscriptions'
// clients connect to (migration 0090 says what moves it and why), and add to sub_conn_users with
// every change of what one client may connect to (migration 0100). They are this binary's, not
// a migration's: migrateUp makes them after the migrations, the same for a new schema, an
// updated one and a restored one. A restore never takes them from its archive: pg_restore runs
// what an archive's entries say, and a backup that came from a chat or a download must not
// bring code along (cli.checkDump). So the functions are made anew each time, and a trigger
// that is missing is made: a trigger changed or gone needs a migration that drops it.
//
// The triggers that move sub_conn_version hold its row until their transaction ends. A writer
// that changes the users' own rows as well (a tariff's save writes its users' server groups)
// takes the version first, and so must every other one (api's deletePool): the version's row
// before the users' rows, or two such writers could wait on each other for good.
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
	// The servers a tariff or a group of clients chooses, and the group a tariff's clients are
	// in: what all their clients stand on (domain.UserServers). Row by row, so that a statement
	// that changes no row moves nothing: a tariff's save clears its choice and writes it again.
	{Routine{"TRIGGER", "tariffs", "tariffs_conn"}, `CREATE TRIGGER tariffs_conn AFTER UPDATE OF chosen_servers ON tariffs FOR EACH ROW
  WHEN (OLD.chosen_servers IS DISTINCT FROM NEW.chosen_servers) EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "tariff_nodes", "tariff_nodes_conn"}, `CREATE TRIGGER tariff_nodes_conn AFTER INSERT OR UPDATE OR DELETE ON tariff_nodes
  FOR EACH ROW EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "tariff_inbounds", "tariff_inbounds_conn"}, `CREATE TRIGGER tariff_inbounds_conn AFTER INSERT OR UPDATE OR DELETE ON tariff_inbounds
  FOR EACH ROW EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_groups", "user_groups_conn"}, `CREATE TRIGGER user_groups_conn AFTER UPDATE OF chosen_servers ON user_groups FOR EACH ROW
  WHEN (OLD.chosen_servers IS DISTINCT FROM NEW.chosen_servers) EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_group_nodes", "user_group_nodes_conn"}, `CREATE TRIGGER user_group_nodes_conn AFTER INSERT OR UPDATE OR DELETE ON user_group_nodes
  FOR EACH ROW EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_group_inbounds", "user_group_inbounds_conn"}, `CREATE TRIGGER user_group_inbounds_conn AFTER INSERT OR UPDATE OR DELETE ON user_group_inbounds
  FOR EACH ROW EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_group_tariffs", "user_group_tariffs_conn_rows"}, `CREATE TRIGGER user_group_tariffs_conn_rows AFTER INSERT OR DELETE ON user_group_tariffs
  FOR EACH ROW EXECUTE FUNCTION sub_conn_bump()`},
	{Routine{"TRIGGER", "user_group_tariffs", "user_group_tariffs_conn"}, `CREATE TRIGGER user_group_tariffs_conn AFTER UPDATE ON user_group_tariffs FOR EACH ROW
  WHEN (OLD.tariff_id IS DISTINCT FROM NEW.tariff_id OR OLD.group_id IS DISTINCT FROM NEW.group_id) EXECUTE FUNCTION sub_conn_bump()`},
	// What one client may connect to: a row of its own in sub_conn_users, never a lock (0100).
	{Routine{"FUNCTION", "", "sub_conn_user_bump()"}, `CREATE OR REPLACE FUNCTION sub_conn_user_bump() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_TABLE_NAME = 'users' THEN
    INSERT INTO sub_conn_users (user_id) VALUES (NEW.id);
  ELSIF TG_OP = 'DELETE' THEN
    INSERT INTO sub_conn_users (user_id) VALUES (OLD.user_id);
  ELSE
    INSERT INTO sub_conn_users (user_id) VALUES (NEW.user_id);
  END IF;
  RETURN NULL;
END
$$`},
	// The stage of a term ending at ends (unix seconds) now, as model.State tells it: 2 over,
	// 1 ending within model.ExpiringWindow, 0 running or without an end. A client's apps get
	// other servers, or none, when it moves on; the housekeeping sliding the term of a client
	// that waits for its first connection moves its end alone.
	{Routine{"FUNCTION", "", "sub_conn_term(bigint)"}, fmt.Sprintf(`CREATE OR REPLACE FUNCTION sub_conn_term(ends bigint) RETURNS smallint LANGUAGE sql STABLE AS $$
  SELECT (CASE WHEN ends IS NULL THEN 0
    WHEN ends <= floor(extract(epoch FROM now()))::bigint THEN 2
    WHEN ends - floor(extract(epoch FROM now()))::bigint <= %d THEN 1
    ELSE 0 END)::smallint
$$`, int64(model.ExpiringWindow/time.Second))},
	// Not the traffic: users_conn and user_pools_conn name their columns, which the traffic
	// batches never set, and a server group's row the first traffic in it makes is in the main
	// traffic, as no row is.
	{Routine{"TRIGGER", "users", "users_conn"}, `CREATE TRIGGER users_conn AFTER UPDATE OF tariff_id, inbounds, status, expires_at ON users FOR EACH ROW
  WHEN (OLD.tariff_id IS DISTINCT FROM NEW.tariff_id OR OLD.inbounds IS DISTINCT FROM NEW.inbounds OR OLD.status IS DISTINCT FROM NEW.status
    OR sub_conn_term(OLD.expires_at) <> sub_conn_term(NEW.expires_at))
  EXECUTE FUNCTION sub_conn_user_bump()`},
	{Routine{"TRIGGER", "user_group_members", "user_group_members_conn_rows"}, `CREATE TRIGGER user_group_members_conn_rows AFTER INSERT OR DELETE ON user_group_members
  FOR EACH ROW EXECUTE FUNCTION sub_conn_user_bump()`},
	{Routine{"TRIGGER", "user_group_members", "user_group_members_conn"}, `CREATE TRIGGER user_group_members_conn AFTER UPDATE ON user_group_members FOR EACH ROW
  WHEN (OLD.group_id IS DISTINCT FROM NEW.group_id) EXECUTE FUNCTION sub_conn_user_bump()`},
	{Routine{"TRIGGER", "user_pools", "user_pools_conn_new"}, `CREATE TRIGGER user_pools_conn_new AFTER INSERT ON user_pools FOR EACH ROW
  WHEN (NEW.mode <> 'main') EXECUTE FUNCTION sub_conn_user_bump()`},
	{Routine{"TRIGGER", "user_pools", "user_pools_conn"}, `CREATE TRIGGER user_pools_conn AFTER UPDATE OF mode, traffic_limit ON user_pools FOR EACH ROW
  WHEN (OLD.mode IS DISTINCT FROM NEW.mode OR OLD.traffic_limit IS DISTINCT FROM NEW.traffic_limit)
  EXECUTE FUNCTION sub_conn_user_bump()`},
	{Routine{"TRIGGER", "user_pools", "user_pools_conn_gone"}, `CREATE TRIGGER user_pools_conn_gone AFTER DELETE ON user_pools FOR EACH ROW
  WHEN (OLD.mode <> 'main') EXECUTE FUNCTION sub_conn_user_bump()`},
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
//
// A schema that lacked a trigger is a new one, a restored one or one of a release without it,
// and its connections' version moves once, to the clock's milliseconds: past every version an
// app was handed before a restore, for servers the restore may have taken back. The client's
// own changes (sub_conn_users) come back with the restore too, and the version an app holds
// puts the connections' first (subsrc.connVersionOf), so no app is handed one of those again.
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
	made := false
	for _, r := range routines {
		if r.Kind == "TRIGGER" && have[r.Table+"."+r.Name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, r.create); err != nil {
			return fmt.Errorf("PostgreSQL %s %s: %w", strings.ToLower(r.Kind), r.Name, err)
		}
		made = made || r.Kind == "TRIGGER"
	}
	if made {
		if _, err := tx.ExecContext(ctx, "SELECT sub_conn_move()"); err != nil {
			return fmt.Errorf("PostgreSQL connections' version: %w", err)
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
