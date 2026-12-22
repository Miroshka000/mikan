package cli

import (
	"bufio"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"mikan/internal/hostname"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/api"
	"mikan/internal/panel/app"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/config"
	"mikan/internal/panel/dnscheck"
	paneldomain "mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

const usage = `mikan — VPN panel on the Citrus core

Commands:
  serve                         run the panel
  admin bootstrap [flags]       first setup: admin, secret paths, address, language
  admin url                     print the panel's link
  admin domain [NAME | --clear] the panel's domain: show it, change it (the old one keeps working), or drop it
  admin address [IP]            the server's address: show it or change it (links use it without a domain)
  admin ports                   the panel's port and the subscriptions' own one, as JSON
  admin reset-password          set a new admin password (ends all sessions and revokes all API keys)
  admin reset-path              give the panel a new secret link
  admin disable-2fa             turn off the admin's 2FA
  admin backup FILE             write a consistent copy of the database while the panel runs
  database migrate              bring the database schema up to date while the panel is stopped
  database backup FILE          write a PostgreSQL archive (pg_dump)
  database restore FILE         restore a PostgreSQL backup offline
  admin inbound list            inbounds: node, name, preset, port
  admin inbound add PRESET [--port PORT] [--node NODE]
                                add an inbound from a preset with fresh keys
  admin inbound set NAME --port PORT [--node NODE]
                                move an inbound to another port; keys and camouflage stay
  admin cert set [--node NODE]  install an own certificate: the chain and the key (PEM) on stdin
  admin cert clear [--node NODE]
                                go back to Let's Encrypt (a node: to its self-signed one)
  admin cert show [--node NODE] what the own certificate is
  admin node list               the panel's nodes
  admin node add --name NAME --host IP [--domain DOMAIN] [--api-port PORT] [--mode auto|manual|expert]
                                add a node; prints its join key
  admin node key NODE           issue a new join key (the old one stops working)
  admin node set NODE [--name] [--host] [--domain] [--enabled] [--mode auto|manual|expert]
  admin targets scan [--node NODE] [--json]
                                look for REALITY camouflage sites next to a node, fastest first
  admin targets check --dest HOST:PORT [--sni NAME] [--node NODE] [--json]
                                check a site as a REALITY camouflage from the node
  admin targets apply --dest HOST:PORT [--sni NAME] (--all | --inbound NAME) [--node NODE]
                                point REALITY inbounds at a site; it is checked first (--force skips)
  health                        check that the panel and its database answer (container healthcheck)
  openapi                       print the OpenAPI spec (for the API client generator)
  version                       print the version
`

func Run(ctx context.Context, args []string, version string, web fs.FS) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch args[0] {
	case "serve":
		cfg, err := config.FromEnv()
		if err != nil {
			return err
		}
		return app.Serve(ctx, cfg, version, web)
	case "admin":
		return adminCmd(ctx, args[1:], version)
	case "database":
		return databaseCmd(ctx, args[1:])
	case "openapi":
		_, humaAPI, err := api.New(api.Deps{Version: version, Now: time.Now})
		if err != nil {
			return err
		}
		out, err := json.MarshalIndent(humaAPI.OpenAPI(), "", "  ")
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(append(out, '\n'))
		return err
	case "version":
		fmt.Println(version)
		return nil
	case "health":
		return health()
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
}

func adminCmd(ctx context.Context, args []string, version string) error {
	if len(args) == 0 {
		return errors.New("admin needs a subcommand\n\n" + usage)
	}
	if args[0] == "backup" {
		return databaseCmd(ctx, args)
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DataDir, store.Options{LocalNodeOff: cfg.LocalNodeOff})
	if err != nil {
		return err
	}
	defer st.Close()
	set := settings.New(st.Q)
	switch args[0] {
	case "bootstrap":
		return bootstrap(ctx, st, set, cfg, args[1:], os.Stdin, os.Stdout)
	case "url":
		return urlCmd(ctx, st, set, os.Stdout, os.Stderr)
	case "domain":
		return domainCmd(ctx, st, set, args[1:], dnscheck.New(), os.Stdout)
	case "address":
		return addressCmd(ctx, st, set, args[1:], dnscheck.New(), os.Stdout)
	case "ports":
		return portsCmd(ctx, set, os.Stdout)
	case "reset-password":
		return resetPassword(ctx, st, args[1:], os.Stdin, os.Stdout)
	case "reset-path":
		return resetPath(ctx, st, set, os.Stdout, os.Stderr)
	case "cert":
		return certCmd(ctx, st, set, cfg.DataDir, args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "node":
		return nodeCmd(ctx, st, cfg.DataDir, version, args[1:], os.Stdout, os.Stderr)
	case "inbound":
		return inboundCmd(ctx, st, cfg, args[1:], os.Stdout, os.Stderr)
	case "targets":
		return targetsCmd(ctx, st, set, cfg, args[1:], os.Stdout, os.Stderr)
	case "disable-2fa":
		return disable2FA(ctx, st, args[1:], os.Stdout, os.Stderr)
	default:
		return fmt.Errorf("unknown admin subcommand %q\n\n%s", args[0], usage)
	}
}

// urlCmd is `admin url`: the panel's link, and the login while the panel has one admin
// (printURL says where each goes).
func urlCmd(ctx context.Context, st *store.Store, set *settings.Settings, stdout, stderr io.Writer) error {
	u, err := panelURL(ctx, set)
	if err != nil {
		return err
	}
	login := ""
	if a, err := findAdmin(ctx, st, ""); err == nil {
		login = a.Username
	}
	printURL(stdout, stderr, u, login)
	return nil
}

// resetPath gives the panel a new secret link and prints it. A panel with no link yet is
// refused, as `admin url` refuses it, before anything is written: bootstrap makes its first
// link, and a path saved here would put a change of link in the activity log and stop the
// panel from warning at its start that it is not set up.
func resetPath(ctx context.Context, st *store.Store, set *settings.Settings, stdout, stderr io.Writer) error {
	if _, err := panelURL(ctx, set); err != nil {
		return err
	}
	if err := settings.Set(ctx, set, settings.KeyAdminPath, secure.Token(24)); err != nil {
		return err
	}
	journal(ctx, st, audit.Entry{Action: "cli.reset_path"}, stderr)
	u, err := panelURL(ctx, set)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "New link (the old one stops working within 5 seconds):")
	fmt.Fprintln(stdout, u)
	return nil
}

// disable2FA turns off the 2FA of the admin --username names, which may be left out when
// there is one admin. His developer mode of addons takes 2FA, so it ends in the same transaction
// and suspends the grants approved in it (addons v3, spec §2.8): the running panel refuses the
// addons from their next request on, as it reads their grants on each.
func disable2FA(ctx context.Context, st *store.Store, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("disable-2fa", flag.ContinueOnError)
	username := fs.String("username", "", "admin login (may be left out when there is one admin)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	a, err := findAdmin(ctx, st, *username)
	if err != nil {
		return err
	}
	grants := v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), time.Now)
	var ended []v3store.EndedDevGrant
	if err := st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetAdminTOTP(ctx, db.SetAdminTOTPParams{ID: a.ID}); err != nil {
			return err
		}
		var err error
		ended, err = grants.TurnOffDevMode(ctx, q, v3auth.DevModeChange{Admin: a.ID, Login: a.Username, TOTPOff: true})
		return err
	}); err != nil {
		return err
	}
	journal(ctx, st, audit.Entry{Action: "cli.disable_2fa", TargetType: "admin", TargetID: a.Username}, stderr)
	fmt.Fprintf(stdout, "2FA is off for %s.\n", a.Username)
	if len(ended) > 0 {
		iids := make([]string, len(ended))
		for i, e := range ended {
			iids[i] = e.IID
		}
		fmt.Fprintf(stdout, "The developer mode of addons ended with it, and the rights approved in it are suspended: %s.\n", strings.Join(iids, ", "))
	}
	return nil
}

// bootstrap sets the panel up. --node-mode is the mode of new nodes and of the panel's own
// node, which a panel installed alone (cfg.LocalNodeOff) has not.
func bootstrap(ctx context.Context, st *store.Store, set *settings.Settings, cfg config.Config, args []string, stdin io.Reader, stdout io.Writer) error {
	f, err := parseBootstrapFlags(args)
	if err != nil {
		return err
	}
	if n, err := st.Q.CountAdmins(ctx); err != nil {
		return err
	} else if n > 0 {
		return errors.New("the panel is already set up; for a new password run `mikan admin reset-password`")
	}
	password, generated, err := readOrGeneratePassword(f.passwordStdin, stdin)
	if err != nil {
		return err
	}
	if err := f.complete(); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	if err := st.Tx(ctx, func(q *db.Queries) error { return f.save(ctx, q, hash, cfg.LocalNodeOff) }); err != nil {
		return err
	}
	u, err := panelURL(ctx, set)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "The panel is ready.")
	fmt.Fprintln(stdout, "  URL:      "+u)
	fmt.Fprintln(stdout, "  Login:    "+f.username)
	if generated {
		fmt.Fprintln(stdout, "  Password: "+password+"   ← shown once, save it")
	}
	return nil
}

type bootstrapFlags struct {
	username, host, domain, email, adminPath, subPath, lang, nodeMode string
	port                                                              int
	passwordStdin                                                     bool
}

// parseBootstrapFlags reads the flags and refuses an address, a language or a mode the panel
// could not run with.
func parseBootstrapFlags(args []string) (bootstrapFlags, error) {
	var f bootstrapFlags
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	fs.StringVar(&f.username, "username", "", "admin login (random by default)")
	fs.StringVar(&f.host, "public-host", "", "public IP or domain of the server (required)")
	fs.IntVar(&f.port, "port", 0, "panel port (required)")
	fs.StringVar(&f.domain, "domain", "", "domain for a Let's Encrypt certificate (optional)")
	fs.StringVar(&f.email, "email", "", "email for Let's Encrypt (optional)")
	fs.StringVar(&f.adminPath, "admin-path", "", "secret path of the panel (random by default)")
	fs.StringVar(&f.subPath, "sub-path", "", "path of subscription links (random by default)")
	fs.StringVar(&f.lang, "lang", "", "default language, en or ru (by default the visitor's browser decides)")
	fs.StringVar(&f.nodeMode, "node-mode", "", "initial node mode: auto, manual, or expert")
	fs.BoolVar(&f.passwordStdin, "password-stdin", false, "read the password from stdin instead of generating one")
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	switch {
	case f.host == "" || f.port <= 0 || f.port > 65535:
		return f, errors.New("--public-host and --port are required")
	case !hostname.Valid(f.host):
		return f, fmt.Errorf("--public-host: want an IP address or a host name, got %q", f.host)
	case f.domain != "" && !hostname.Valid(f.domain):
		return f, fmt.Errorf("--domain: want a host name like vpn.example.com, got %q", f.domain)
	case f.lang != "" && !settings.ValidLang(f.lang):
		return f, fmt.Errorf("--lang: want en or ru, got %q", f.lang)
	case f.nodeMode != "" && !paneldomain.ValidNodeMode(f.nodeMode):
		return f, fmt.Errorf("--node-mode: want auto, manual or expert, got %q", f.nodeMode)
	}
	return f, nil
}

// complete makes the secret paths and the login left out and checks the ones given.
func (f *bootstrapFlags) complete() error {
	if f.adminPath == "" {
		f.adminPath = secure.Token(24)
	}
	if f.subPath == "" {
		f.subPath = secure.Token(12)
	}
	if err := validPathSegment(f.adminPath, 16); err != nil {
		return fmt.Errorf("--admin-path: %w", err)
	}
	if err := validPathSegment(f.subPath, 8); err != nil {
		return fmt.Errorf("--sub-path: %w", err)
	}
	f.username = strings.ToLower(strings.TrimSpace(f.username))
	if f.username == "" {
		f.username = secure.Login()
	}
	if err := validLogin(f.username); err != nil {
		return fmt.Errorf("--username: %w", err)
	}
	return nil
}

// save writes the admin with the password hash and the settings in the transaction of q.
// --node-mode sets the panel's own node too, unless the panel is installed without one
// (localNodeOff): an own node its database has all the same (a backup's) is not set up here.
func (f *bootstrapFlags) save(ctx context.Context, q *db.Queries, hash string, localNodeOff bool) error {
	now := time.Now()
	if _, err := q.CreateAdmin(ctx, db.CreateAdminParams{Username: f.username, PasswordHash: hash, CreatedAt: now.Unix()}); err != nil {
		return err
	}
	values := map[string]any{
		settings.KeyAdminPath: f.adminPath, settings.KeySubPath: f.subPath,
		settings.KeyPublicHost: f.host, settings.KeyPanelPort: f.port,
		settings.KeyDomain: f.domain, settings.KeyACMEEmail: f.email,
	}
	if f.lang != "" {
		values[settings.KeyDefaultLang] = f.lang
	}
	if f.nodeMode != "" {
		values[settings.KeyDefaultNodeMode] = f.nodeMode
		values[settings.KeyModeWizardDone] = true
	}
	if f.nodeMode != "" && !localNodeOff {
		if err := q.SetNodeMode(ctx, db.SetNodeModeParams{Mode: f.nodeMode, UpdatedAt: now.Unix(), ID: store.LocalNode}); err != nil {
			return err
		}
	}
	set := settings.New(q)
	for k, v := range values {
		if err := settings.Set(ctx, set, k, v); err != nil {
			return err
		}
	}
	return audit.Write(ctx, q, now, audit.Entry{Action: "cli.bootstrap", TargetType: "admin", TargetID: f.username})
}

func resetPassword(ctx context.Context, st *store.Store, args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	username := fs.String("username", "", "admin login (may be left out when there is one admin)")
	passwordStdin := fs.Bool("password-stdin", false, "read the password from stdin instead of generating one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	a, err := findAdmin(ctx, st, *username)
	if err != nil {
		return err
	}
	password, generated, err := readOrGeneratePassword(*passwordStdin, stdin)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	var keys, passkeys, identities int64
	err = st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetAdminPassword(ctx, db.SetAdminPasswordParams{PasswordHash: hash, ID: a.ID}); err != nil {
			return err
		}
		if err := q.DeleteAdminSessions(ctx, a.ID); err != nil {
			return err
		}
		// This is what an owner runs on the server after losing the panel or suspecting a
		// hijacked session: a key, a passkey or an account linked from that session must not
		// survive it. Scripts get new keys from the admin panel, the admin adds the passkeys
		// and links the accounts again.
		keys, err = q.DeleteAPIKeysOf(ctx, a.ID)
		if err != nil {
			return err
		}
		if passkeys, err = q.DeleteAdminPasskeysOf(ctx, a.ID); err != nil {
			return err
		}
		if identities, err = q.DeleteAdminIdentitiesOf(ctx, a.ID); err != nil {
			return err
		}
		return audit.Write(ctx, q, time.Now(), audit.Entry{Action: "cli.reset_password", TargetType: "admin", TargetID: a.Username, Details: map[string]any{"keys_revoked": keys, "passkeys_revoked": passkeys, "identities_revoked": identities}})
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "The password of %s is changed, all sessions are ended, %d API keys, %d passkeys and %d linked accounts are revoked.\n", a.Username, keys, passkeys, identities)
	if generated {
		fmt.Fprintln(stdout, "New password: "+password+"   ← shown once")
	}
	return nil
}

// health is the container healthcheck: the panel must answer "/" with its bare 404.
func health() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	scheme := "https"
	if cfg.Dev {
		scheme = "http"
	}
	// Liveness of the local listener only; the certificate is not what is being checked.
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if err := probe(c, scheme+"://"+net.JoinHostPort(host, port)+"/"); err != nil {
		return err
	}
	// A panel that answers but has lost its database serves nothing but errors. One bare
	// query on a connection of its own: no pool, no migrations.
	dsn, err := store.DatabaseURL()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := store.Ping(ctx, dsn); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	fmt.Println("ok")
	return nil
}

// probe asks the panel's root: any answer short of a server error means it serves. The
// root is a 404, or the admin's own site (data/www) with its 200: a health check that
// wanted the 404 called a panel with a site unhealthy, and updates gave it up.
func probe(c *http.Client, url string) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func readOrGeneratePassword(fromStdin bool, r io.Reader) (string, bool, error) {
	if !fromStdin {
		return secure.Token(32), true, nil
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	pw := strings.TrimRight(line, "\r\n")
	if len(pw) < auth.MinPassword {
		return "", false, fmt.Errorf("the password must be at least %d characters long", auth.MinPassword)
	}
	return pw, false, nil
}

// printURL: stdout carries only the link, because the host `mikan` script of every
// installed version parses it (`mikan update` waits for the panel with it); the login goes
// to stderr, which still shows in a terminal.
func printURL(stdout, stderr io.Writer, url, login string) {
	fmt.Fprintln(stdout, url)
	if login != "" {
		fmt.Fprintln(stderr, "Login: "+login)
	}
}

// findAdmin resolves --username; an empty name means "the only admin", since the login
// is random since 0.1.2 and nobody should have to look it up to reset a password.
func findAdmin(ctx context.Context, st *store.Store, username string) (db.Admin, error) {
	if username != "" {
		a, err := st.Q.GetAdminByUsername(ctx, strings.ToLower(strings.TrimSpace(username)))
		if errors.Is(err, sql.ErrNoRows) {
			return a, fmt.Errorf("no admin %q", username)
		}
		return a, err
	}
	admins, err := st.Q.ListAdmins(ctx)
	if err != nil {
		return db.Admin{}, err
	}
	switch len(admins) {
	case 0:
		return db.Admin{}, errors.New("no admins: the panel is not set up")
	case 1:
		return admins[0], nil
	}
	return db.Admin{}, errors.New("there are several admins: pass --username")
}

func validLogin(s string) error {
	if len(s) < 3 || len(s) > 32 {
		return errors.New("a login is 3 to 32 characters long")
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return errors.New("a login may have only a-z, 0-9, dots, dashes and underscores")
		}
	}
	return nil
}

func validPathSegment(s string, minLen int) error {
	if len(s) < minLen || len(s) > 64 {
		return fmt.Errorf("must be %d to 64 characters long", minLen)
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return errors.New("may have only Latin letters, digits, - and _")
		}
	}
	return nil
}

func panelURL(ctx context.Context, set *settings.Settings) (string, error) {
	ep, err := set.Endpoint(ctx)
	if err != nil {
		return "", err
	}
	p, err := set.Paths(ctx)
	if err != nil {
		return "", err
	}
	if ep.URL() == "" || p.Admin == "" {
		return "", errors.New("the panel is not set up: run `mikan admin bootstrap`")
	}
	return ep.URL() + "/" + p.Admin + "/", nil
}
