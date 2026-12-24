package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func readFile(p string) ([]byte, error) { return os.ReadFile(p) }

// ---- managed databases ----------------------------------------------------------------

func appsDatabasesCmd() *Command {
	return &Command{
		Name: "databases", Aliases: []string{"database", "db", "dbs"}, Short: "Managed Postgres, MariaDB, MySQL, Redis and Valkey: list, create, backups, restore", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List your databases", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/managed-databases", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					names := serverNames(cl)
					var rows [][]string
					for _, x := range list(d) {
						rows = append(rows, []string{str(x, "uuid"), str(x, "engine"), str(x, "tier"), placementName(x, names), str(x, "status")})
					}
					table(c, []string{"UUID", "ENGINE", "TIER", "RUNS ON", "STATUS"}, rows)
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one database (no password)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, x)
					}
					bk, _ := num(x, "backup_bytes")
					pooled := str(x, "pooled_port")
					if pooled == "0" {
						pooled = "" // only Postgres has a pooled port
					}
					kv(c, "UUID", str(x, "uuid"), "Name", str(x, "name"), "Engine", str(x, "engine"), "Version", str(x, "version"), "Extensions", str(x, "extensions"), "Tier", str(x, "tier"), "Runs on", placementName(x, serverNames(cl)),
						"Status", str(x, "status"), "Hostname", str(x, "hostname"), "Private hostname", str(x, "private_hostname"), "Port", str(x, "port"), "Pooled port", pooled,
						"Variable", str(x, "env_key"), "Last backup", str(x, "last_backup_at"), "Backups stored", bytesHuman(bk),
						"Operation", str(x, "operation_id"), "Error", str(x, "error_code"), "Created", str(x, "created_at"))
					printDBStorage(c, x)
					printDatabaseUsage(c, x)
					if str(x, "upgrade_to") == "17" && str(x, "status") == "ready" {
						c.Info("This database can be upgraded to Postgres 17 for free: hostwolf apps databases upgrade %s", str(x, "uuid"))
					}
					if m, ok := x.(map[string]any); ok && m["extensions_ready"] == false {
						c.Info("pgvector and PostGIS need one 30-second restart on this older database: add --confirm-restart to 'databases extensions'.")
					}
					return nil
				},
			},
			{
				Name: "catalog", Short: "Engines, tiers and the servers a database can run on", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/managed-databases/catalog", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					printDatabaseCatalog(c, d)
					return nil
				},
			},
			{
				Name: "create", Short: "Create a database on one of your app servers (free), your database servers, or a new database server", MaxArgs: 0,
				Long: `--server puts it on one of your app servers: free, and it goes down with that
server. --db-server puts it on a database server you rent. --new-server orders a
database server together with the database (--size s|m|l|xl|ds|dm|dl|dxl and --city, see
'databases catalog'): without --confirm it shows the server's price and changes
nothing; with --confirm the server is paid from your account credit and the
database is created on it when the server is ready (the database itself is free).
Postgres defaults to version 17; high availability needs 16 (--version 16). A Postgres 17
database cannot be converted to high availability later: create a new Postgres 16 database
(then 'databases enable-ha' on it) and move your data into it with a backup and restore, or
with pg_dump and pg_restore.`,
				Examples: []string{"hostwolf apps databases create --engine postgres --server my-server --wait", "hostwolf apps databases create --engine redis --db-server db-1 --tier medium", "hostwolf apps databases create --engine postgres --new-server --size s --city nuremberg --confirm --wait"},
				Flags: func(f *flagSet) {
					f.String("engine", "", "postgres, mariadb, mysql, redis (runs Valkey 8; valkey is also accepted)")
					f.String("version", "", "Postgres 16 or 17 (default 17; high availability needs 16)")
					f.String("extensions", "", "Postgres extensions, comma-separated: vector,postgis,pg_trgm,uuid-ossp,citext,hstore,pgcrypto,unaccent,pg_stat_statements")
					f.String("tier", "small", "small, medium or large (memory/CPU limit)")
					f.String("server", "", "App server (uuid or name) to run it on, free")
					f.String("db-server", "", "Database server to run it on: its uuid from 'hostwolf apps servers' or its id from 'databases catalog'")
					f.Bool("new-server", false, "Order a new database server with the database (needs --size and --city; the database is free on it)")
					f.String("size", "", "With --new-server: the database server size: s, m, l, xl or ds, dm, dl, dxl (see 'databases catalog')")
					f.String("city", "", "With --new-server: the city key of the database server (see 'databases catalog')")
					f.String("name", "", "Database name: lowercase letters, digits and underscores, not starting with a digit (default app). Another name is refused and the answer names the one to use")
					f.Bool("open-to-everyone", false, "Let every address connect (the password and TLS are the only gate). Default: only your team's own servers; other addresses go in 'databases trusted-sources set'")
					f.Bool("wait", false, "Wait until it is ready")
					f.String("storage", "", "disk (default: the server's own disk, fastest, fixed to the tier) or growable (storage that grows automatically)")
					f.Int("grow-max-gb", 0, "With --storage growable: the limit it may grow to, 10 to 1000 GB")
					confirmFlag(f, "With --new-server: order the server at the shown price. With --storage growable: create it (it is billed for the GB it has)")
					f.String("max-price", "", maxPriceHelp)
					f.String("idempotency-key", "", "Reuse a key when retrying so one database is never created twice")
				},
				Run: func(c *Ctx) error {
					engine := c.String("engine")
					if engine == "" {
						return usagef("--engine is required (postgres, mariadb, mysql, redis (runs Valkey 8; valkey is also accepted))")
					}
					newPlacement, err := newServerPlacement(c)
					if err != nil {
						return err
					}
					if newPlacement == nil && (c.String("server") == "") == (c.String("db-server") == "") {
						return usagef("pass either --server (an app server), --db-server or --new-server")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					placement := map[string]any{}
					if newPlacement != nil {
						placement = newPlacement
					} else if s := c.String("server"); s != "" {
						srv, err := resolvePurchased(cl, s)
						if err != nil {
							return err
						}
						placement = map[string]any{"kind": "included", "server_uuid": str(srv, "uuid")}
					} else {
						placement = map[string]any{"kind": "own", "server_id": c.String("db-server")}
					}
					body := map[string]any{"engine": engine, "tier": c.String("tier"), "placement": placement}
					if c.String("version") != "" || c.String("extensions") != "" {
						if engine != "postgres" {
							return usagef("--version and --extensions require --engine postgres")
						}
						if version := c.String("version"); version != "" {
							if version != "16" && version != "17" {
								return usagef("--version must be 16 or 17")
							}
							body["version"] = version
						}
						if value := c.String("extensions"); value != "" {
							body["extensions"] = strings.Split(value, ",")
						}
					}
					if n := c.String("name"); n != "" {
						body["name"] = n
					}
					if c.Bool("open-to-everyone") {
						body["open_to_everyone"] = true
					}
					if err := applyMaxPrice(c, body); err != nil {
						return err
					}
					if err := applyCreateStorage(c, cl, body); err != nil {
						return err
					}
					key := firstNonEmpty(c.String("idempotency-key"), newUUID())
					var db any
					if newPlacement != nil {
						if db, err = createOnNewServer(c, cl, body, key); err != nil {
							return err
						}
					} else {
						r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
						if err != nil {
							return retryKeyError(err, key)
						}
						db = r.Data
					}
					if c.Bool("wait") {
						if !c.JSON {
							c.Info("Database %s is %s; waiting until it is ready…", str(db, "uuid"), str(db, "status"))
						}
						if db, err = waitDB(c, cl, str(db, "uuid")); err != nil {
							return err
						}
					}
					if c.JSON {
						return printJSON(c, db)
					}
					c.Printf("Database %s (%s) is %s.\n", str(db, "uuid"), str(db, "engine"), str(db, "status"))
					c.Printf("Connect an app: hostwolf apps databases attach %s <app>\n", str(db, "uuid"))
					return nil
				},
			},
			dbStorageQuoteCmd(),
			dbAddStorageCmd(),
			dbStorageLimitCmd(),
			dbMoveCmd(),
			dbRotatePasswordCmd(),
			dbRestartCmd(),
			dbUsersCmd(),
			dbMetricsCmd(),
			dbSlowQueriesCmd(),
			dbSlowQueriesEnableCmd(),
			dbHaCmd(),
			dbEnableHaCmd(),
			dbSwitchoverCmd(),
			dbRestoreWindowCmd(),
			dbRestoreToTimeCmd(),
			appsDbTrustedSourcesCmd(),
			{
				Name: "extensions", Short: "Enable Postgres extensions without removing existing ones", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Long: `A database created before pgvector and PostGIS were available restarts once
(about 30 seconds, nothing is lost) to get their packages: add --confirm-restart
to agree. 'databases get' shows extensions_ready=false for those. Databases created
since, and upgraded ones, never restart.`,
				Flags: func(f *flagSet) {
					f.String("extensions", "", "Comma-separated extension names (vector,postgis,pg_trgm,uuid-ossp,citext,hstore,pgcrypto,unaccent,pg_stat_statements)")
					f.Bool("confirm-restart", false, "Agree to the one restart an older database needs for pgvector/PostGIS")
				},
				Run: func(c *Ctx) error {
					if c.String("extensions") == "" {
						return usagef("--extensions is required")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					db, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					body := map[string]any{"extensions": strings.Split(c.String("extensions"), ",")}
					if c.Bool("confirm-restart") {
						body["confirm_restart"] = true
					}
					result, err := cl.Send("POST", "/managed-databases/"+pe(str(db, "uuid"))+"/extensions", body)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, result)
					}
					c.Printf("Extension operation started. Existing extensions and data are kept.\n")
					return nil
				},
			},
			{
				Name: "upgrade", Short: "Upgrade a Postgres 16 database to 17 (shows the quote; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Long: `Copies the data into a new Postgres 17 database on the same server, checks every
row, then switches over: same address, login and apps. It is free. The database
does not accept writes meanwhile: minutes even for a small database, much longer
for a big one (the quote says how long for yours; a 280 MB database on Small took
about 17 minutes). If anything does not match, the database stays on 16
untouched. A copy taken at the start is kept 7 days as a restore point and restores
into a new Postgres 16 database. Databases with high availability stay on 16 for now.
Without --confirm this only prints the quote.`,
				Examples: []string{"hostwolf apps databases upgrade my-db", "hostwolf apps databases upgrade my-db --confirm --wait"},
				Flags: func(f *flagSet) {
					confirmFlag(f, "Start the upgrade")
					f.Bool("wait", false, "Wait until the upgrade is done")
					f.Bool("paused", false, "Accept a paused upgrade (writes stop during the copy) when the quote says it is needed")
					f.String("idempotency-key", "", "Reuse a key when retrying so the upgrade is queued once")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					quote, err := cl.Get("/managed-databases/"+pe(str(x, "uuid"))+"/upgrade-quote", nil)
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						if c.JSON {
							if err := printJSON(c, quote); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: "Nothing was changed. Run the same command with --confirm to go ahead."}
						}
						c.Printf("Upgrade %s from Postgres %s to %s: free, %s with no writes (bigger databases and smaller sizes take longer).\n", str(x, "uuid"), str(quote, "from"), str(quote, "to"), downtimeText(quote))
						if m, ok := quote.(map[string]any); ok && m["enough_space"] == false {
							c.Printf("The server does not have enough free disk for the copy yet. Free some space or move the database to a bigger server first.\n")
						}
					}
					if err := needConfirm(c, fmt.Sprintf("upgrade the database %s to Postgres 17 (it stops accepting writes for %s)", str(x, "uuid"), downtimeText(quote))); err != nil {
						return err
					}
					needPaused := field(quote, "paused_confirmation_required") == true
					if needPaused && !c.Bool("paused") {
						return &ExitError{Code: exitConfirm, Msg: "Not done: this upgrade stops writes while the data is copied.\nRun the same command again with --confirm --paused to accept that."}
					}
					body := map[string]any{"to": "17", "confirm": true}
					if needPaused {
						body["execution_mode"] = "paused"
					}
					key := firstNonEmpty(c.String("idempotency-key"), newUUID())
					r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(x, "uuid")) + "/upgrade", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
					if err != nil {
						return err
					}
					if c.Bool("wait") {
						if !c.JSON {
							c.Info("Upgrading %s to Postgres 17; waiting until it is done…", str(x, "uuid"))
						}
						db, err := waitDB(c, cl, str(x, "uuid"))
						if err != nil {
							return err
						}
						if str(db, "version") != "17" {
							return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the upgrade did not go through (%s). The database is still on Postgres %s with all its data.", firstNonEmpty(str(db, "error_code"), "unknown"), str(db, "version"))}
						}
						if c.JSON {
							return printJSON(c, db)
						}
						c.Printf("Database %s now runs Postgres 17. The connection URL did not change.\n", str(x, "uuid"))
						return nil
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Upgrade started (operation %s). The connection URL stays the same; follow it with 'hostwolf apps databases get %s'.\n", str(r.Data, "id"), str(x, "uuid"))
					return nil
				},
			},
			{
				Name: "connection", Aliases: []string{"url"}, Short: "Connection URLs (password hidden unless --show-password)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Long:  "Needs a token with read:sensitive. The url is for your app; direct_url reaches the engine itself (migrations, LISTEN/NOTIFY). Postgres: url and direct_url use sslmode=require; verified_url and verified_direct_url also check the server certificate (psql 16 or newer).",
				Flags: func(f *flagSet) { f.Bool("show-password", false, "Print the URLs with the password") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get("/managed-databases/"+pe(str(x, "uuid"))+"/connection", nil)
					if err != nil {
						return err
					}
					if m, ok := d.(map[string]any); ok && !c.Bool("show-password") {
						for k, v := range m {
							if s, ok := v.(string); ok && strings.Contains(s, "://") {
								m[k] = maskURL(s)
							}
							if k == "password" {
								m[k] = "****"
							}
						}
					}
					if c.JSON {
						return printJSON(c, d)
					}
					printGeneric(c, d)
					if !c.Bool("show-password") {
						c.Info("Password hidden; add --show-password to print it.")
					}
					return nil
				},
			},
			{
				Name: "attach", Aliases: []string{"connect"}, Short: "Save the connection URL on an app as DATABASE_URL (or REDIS_URL)", Args: "<database> <app>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.String("env-key", "", "Save under another variable name, e.g. DATABASE_URL_2")
					f.Bool("overwrite", false, "Replace an existing variable with that name")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					a, err := resolveApp(cl, c.Arg(1))
					if err != nil {
						return err
					}
					body := map[string]any{"application_uuid": str(a, "uuid")}
					if k := c.String("env-key"); k != "" {
						body["env_key"] = k
					}
					if c.Bool("overwrite") {
						body["overwrite"] = true
					}
					d, err := cl.Send("POST", "/managed-databases/"+pe(str(x, "uuid"))+"/attach", body)
					if err != nil {
						var ae *APIError
						if errors.As(err, &ae) && ae.Status == 409 {
							sug := str(ae.Body, "suggested_env_key")
							return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nNothing was saved. Use --env-key %s, or --overwrite to replace it.", ae.Message, firstNonEmpty(sug, "DATABASE_URL_2"))}
						}
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Saved %s on %s. Deploy or restart the app to use it.\n", firstNonEmpty(str(d, "env_keys"), str(d, "env_key")), str(a, "name"))
					if h := str(d, "hint"); h != "" {
						c.Println(h)
					}
					return nil
				},
			},
			{
				Name: "backups", Aliases: []string{"restore-points"}, Short: "List restore points (nightly, manual and safety copies)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get("/managed-databases/"+pe(str(x, "uuid"))+"/restore-points", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					withSize := false
					for _, p := range list(d) {
						size := ""
						if b, ok := num(p, "size_bytes"); ok {
							size = bytesHuman(b)
							withSize = true
						}
						rows = append(rows, []string{str(p, "id"), firstNonEmpty(str(p, "kind"), str(p, "type")), firstNonEmpty(str(p, "created_at"), str(p, "time"), str(p, "at")), size})
					}
					// The service lists a restore point without its size (only the database's total backup size is measured): no empty SIZE column.
					headers := []string{"POINT", "KIND", "TIME"}
					if withSize {
						headers = append(headers, "SIZE")
					} else {
						for i := range rows {
							rows[i] = rows[i][:3]
						}
					}
					table(c, headers, rows)
					return nil
				},
			},
			{
				Name: "backup", Short: "Start an extra backup now", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Send("POST", "/managed-databases/"+pe(str(x, "uuid"))+"/backups", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("%s\n", firstNonEmpty(str(d, "message"), "Backup started."))
					return nil
				},
			},
			{
				Name: "restore", Short: "Restore a point into a new database, or over this one with --target same --confirm", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Long: `--target new (default) creates a fresh database from the point: give --server or
--db-server (and --tier) like for create. --target same overwrites this
database; a verified safety copy is taken first, and it needs --confirm.`,
				Examples: []string{"hostwolf apps databases restore my-db --point <point id from backups> --server my-server", "hostwolf apps databases restore my-db --point <id> --target same --confirm"},
				Flags: func(f *flagSet) {
					f.String("point", "", "Restore point id (see 'databases backups')")
					f.String("target", "new", "new or same")
					f.String("server", "", "--target new: app server to put the copy on")
					f.String("db-server", "", "--target new: database server to put the copy on")
					f.String("tier", "", "--target new: small, medium or large")
					f.String("name", "", "--target new: name of the copy (lowercase letters, digits, underscores; another name is refused and the answer names the one to use)")
					confirmFlag(f, "--target same: overwrite this database (after a safety copy)")
				},
				Run: func(c *Ctx) error {
					point, target := c.String("point"), c.String("target")
					if point == "" {
						return usagef("--point is required (see 'hostwolf apps databases backups <database>')")
					}
					if target != "new" && target != "same" {
						return usagef("--target must be new or same")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					body := map[string]any{"point_id": point, "target": target}
					if target == "same" {
						if err := needConfirm(c, fmt.Sprintf("overwrite database %s with restore point %s (a safety copy is taken first)", str(x, "uuid"), point)); err != nil {
							return err
						}
						body["confirm"] = true
					} else {
						switch {
						case c.String("server") != "":
							srv, err := resolvePurchased(cl, c.String("server"))
							if err != nil {
								return err
							}
							body["placement"] = map[string]any{"kind": "included", "server_uuid": str(srv, "uuid")}
						case c.String("db-server") != "":
							body["placement"] = map[string]any{"kind": "own", "server_id": c.String("db-server")}
						}
						if t := c.String("tier"); t != "" {
							body["tier"] = t
						}
						if n := c.String("name"); n != "" {
							body["name"] = n
						}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(x, "uuid")) + "/restore", Body: body, Headers: map[string]string{"Idempotency-Key": newUUID()}})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("%s\n", firstNonEmpty(str(r.Data, "message"), "Restore started."))
					if u := str(r.Data, "uuid"); u != "" && u != str(x, "uuid") {
						c.Printf("New database: %s\n", u)
					}
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm"}, Short: "Delete a database (a final copy is kept 7 days); needs --confirm", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) {
					confirmFlag(f, "Really delete it")
					f.Bool("delete-server", false, "Also delete the database server this database ordered, when no other database runs on it (otherwise it keeps running and billing)")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					x, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					what := fmt.Sprintf("delete the %s database %s (a final encrypted copy is kept for 7 days)", str(x, "engine"), firstNonEmpty(str(x, "name"), str(x, "uuid")))
					if c.Bool("delete-server") {
						what += " and its database server"
					}
					if err := needConfirm(c, what); err != nil {
						return err
					}
					var body any
					if c.Bool("delete-server") {
						body = map[string]any{"delete_server": true}
					}
					d, err := cl.Send("DELETE", "/managed-databases/"+pe(str(x, "uuid")), body)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("%s\n", firstNonEmpty(str(d, "message"), "Database deletion started."))
					return nil
				},
			},
		},
	}
}

// serverNames maps the uuids of the team's servers to "name (city)" for placement columns (best effort).
func serverNames(cl *Client) map[string]string {
	out := map[string]string{}
	all, err := getAllPages(cl, "/hostwolf/servers", nil)
	if err != nil {
		return out
	}
	d := any(all)
	for _, s := range list(d) {
		label := str(s, "name")
		if city := str(s, "city"); city != "" {
			label += " (" + city + ")"
		}
		for _, k := range []string{"uuid", "server_uuid"} {
			if id := str(s, k); id != "" {
				out[id] = label
			}
		}
	}
	// A database server is named by its id in a database's placement (srv_…): the catalog says which of the team's servers it is.
	if d, err := cl.Get("/managed-databases/catalog", nil); err == nil {
		for _, srv := range list(field(d, "database_servers")) {
			if label, ok := out[str(srv, "server_uuid")]; ok && str(srv, "server_id") != "" {
				out[str(srv, "server_id")] = label
			}
		}
	}
	return out
}

// placementName is placementText with the server's name and city instead of its uuid when known.
func placementName(x any, names map[string]string) string {
	p := field(x, "placement")
	if p != nil {
		for _, k := range []string{"server_uuid", "server_id"} {
			if n, ok := names[str(p, k)]; ok {
				switch str(p, "kind") {
				case "included":
					return "app server " + n
				case "own":
					return "database server " + n
				}
			}
		}
	}
	return placementText(x)
}

func placementText(x any) string {
	p := field(x, "placement")
	if p == nil {
		return ""
	}
	label := firstNonEmpty(str(p, "server_name"), str(p, "label"), str(p, "hostname"), str(p, "server_uuid"), str(p, "server_id"))
	switch str(p, "kind") {
	case "included":
		return "app server " + label
	case "own":
		return "database server " + label
	case "cluster":
		return "cluster " + label
	}
	return strings.TrimSpace(str(p, "kind") + " " + label)
}

// printDatabaseCatalog prints the engines, the tiers' limits and where a database can run (was raw JSON).
func printDatabaseCatalog(c *Ctx, d any) {
	var engines []string
	for _, e := range list(field(d, "engines")) {
		engines = append(engines, fmt.Sprint(e))
	}
	c.Printf("Engines: %s\n\n", strings.Join(engines, ", "))
	var rows [][]string
	for _, t := range []string{"small", "medium", "large"} {
		if l := field(field(d, "tiers"), t); l != nil {
			rows = append(rows, []string{t, str(l, "memory_mb") + " MB", str(l, "cpu_millis") + "m", str(l, "storage_gb") + " GB"})
		}
	}
	table(c, []string{"TIER", "MEMORY", "CPU", "STORAGE"}, rows)
	rows = nil
	for _, s := range list(field(d, "app_servers")) {
		r := field(s, "room")
		rows = append(rows, []string{"app server (free)", str(s, "name"), str(s, "server_uuid"), str(r, "memory_mb") + " MB / " + str(r, "cpu_millis") + "m / " + str(r, "storage_gb") + " GB"})
	}
	for _, s := range list(field(d, "database_servers")) {
		r := field(s, "room")
		rows = append(rows, []string{"database server", firstNonEmpty(str(s, "name"), str(s, "hostname")), firstNonEmpty(str(s, "server_id"), str(s, "id")), str(r, "memory_mb") + " MB / " + str(r, "cpu_millis") + "m / " + str(r, "storage_gb") + " GB"})
	}
	c.Printf("\n")
	if len(rows) == 0 {
		c.Printf("No servers yet: rent an app server or a database server first, or order one with the database (databases create --new-server).\n")
		printDatabaseServerOptions(c, d)
		return
	}
	table(c, []string{"RUNS ON", "SERVER", "ID", "ROOM LEFT (MEMORY / CPU / DISK)"}, rows)
	printDatabaseServerOptions(c, d)
}

// downtimeText: the quote's write pause as "about 1 minute" / "about 18 minutes" (always rounded up, never less than a
// minute). When the fleet could not measure the database the fixed minute is not an answer: say so and give the rate.
func downtimeText(quote any) string {
	m, _ := quote.(map[string]any)
	if known, ok := m["downtime_known"].(bool); ok && !known {
		perGB := 1
		if v, ok := num(m, "seconds_per_gib"); ok && v > 60 {
			perGB = (int(v) + 59) / 60
		}
		return fmt.Sprintf("an unknown time (the size could not be measured just now; plan on about %d minutes for every 1 GB of data)", perGB)
	}
	seconds := 60
	if v, ok := num(m, "downtime_seconds"); ok && int(v) > seconds {
		seconds = int(v)
	}
	if minutes := (seconds + 59) / 60; minutes > 1 {
		return fmt.Sprintf("about %d minutes", minutes)
	}
	return "about 1 minute"
}

func waitDB(c *Ctx, cl *Client, uuid string) (any, error) {
	deadline := time.Now().Add(20 * time.Minute)
	for {
		d, err := cl.Get("/managed-databases/"+pe(uuid), nil)
		if err != nil {
			return nil, err
		}
		switch str(d, "status") {
		case "ready":
			return d, nil
		case "failed", "deleted", "deleting":
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: database %s is %s (%s).", uuid, str(d, "status"), str(d, "error_code"))}
		}
		if time.Now().After(deadline) {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: database %s is still %s after 20 minutes.", uuid, str(d, "status"))}
		}
		cl.Sleep(10 * time.Second)
	}
}

// ---- storage volumes ------------------------------------------------------------------

func appsVolumesCmd() *Command {
	return &Command{
		Name: "volumes", Aliases: []string{"volume", "vol"}, Short: "Storage volumes on your servers: list, create, resize, backups, delete", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List volumes (all, or one server's)", Args: "[server]", MaxArgs: 1,
				Flags: func(f *flagSet) { f.Bool("detached", false, "Only detached volumes") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					var d any
					if c.Arg(0) != "" {
						s, err := resolvePurchased(cl, c.Arg(0))
						if err != nil {
							return err
						}
						d, err = cl.Get("/hostwolf/servers/"+pe(str(s, "uuid"))+"/volumes", nil)
						if err != nil {
							return err
						}
					} else {
						q := url.Values{}
						if c.Bool("detached") {
							q.Set("status", "detached")
						}
						if d, err = cl.Get("/hostwolf/volumes", q); err != nil {
							return err
						}
					}
					if c.JSON {
						return printJSON(c, d)
					}
					names := map[string]string{}
					if all, err := getAllPages(cl, "/hostwolf/servers", nil); err == nil {
						for _, sv := range all {
							names[str(sv, "uuid")] = str(sv, "name")
						}
					}
					var rows [][]string
					for _, v := range list(d) {
						backups := ""
						if boolean(v, "backups") {
							backups = "on"
						}
						// A volume that is not ready yet has no price: say so instead of printing a bare "/mo".
						price := "pending"
						if m := money(v, "monthly_price"); m != "" {
							price = m + "/mo"
						}
						rows = append(rows, []string{str(v, "id"), str(v, "size_gb") + " GB", str(v, "status"), firstNonEmpty(str(v, "server_name"), names[str(v, "server_uuid")], str(v, "server_uuid")), firstNonEmpty(str(v, "mount_path"), "-"), backups, price})
					}
					table(c, []string{"VOLUME", "SIZE", "STATUS", "SERVER", "MOUNT", "BACKUPS", "PRICE"}, rows)
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one volume", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/hostwolf/volumes/"+pe(c.Arg(0)), nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					printGeneric(c, d)
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"add"}, Short: "Add a volume to a server (shows the price; --confirm to add it)", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Examples: []string{"hostwolf apps volumes create my-server --size 20", "hostwolf apps volumes create my-server --size 20 --backups --confirm"},
				Flags: func(f *flagSet) {
					f.Int("size", 0, "Size in GB")
					f.Bool("backups", false, "Turn on nightly backups (billed per GB stored)")
					f.Int("autogrow-max", 0, "Let it grow by itself at 85% full up to this many GB")
					confirmFlag(f, "Add it at the quoted price")
				},
				Run: func(c *Ctx) error {
					if c.Int("size") <= 0 {
						return usagef("--size (GB) is required")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolvePurchased(cl, c.Arg(0))
					if err != nil {
						return err
					}
					// Always explicit: the API turns backups on when the field is missing, but without --backups
					// the customer asked for none (found live 2026-10-19: backups were on and billed).
					body := map[string]any{"size_gb": c.Int("size"), "backups": c.Bool("backups")}
					if c.IsSet("autogrow-max") {
						body["autogrow_max_gb"] = c.Int("autogrow-max")
					}
					return quoteThenDo(c, cl, Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(s, "uuid")) + "/volumes", Body: body, Headers: map[string]string{"Idempotency-Key": newUUID()}, Idempotent: true},
						func(d any) {
							c.Printf("Volume %s is being added (%s GB). It is mounted at %s in about a minute.\n", str(d, "id"), str(d, "size_gb"), firstNonEmpty(str(d, "mount_path"), "/mnt/volume-<id>"))
						})
				},
			},
			{
				Name: "resize", Aliases: []string{"grow"}, Short: "Enlarge a volume (shows the price; --confirm to go ahead)", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) {
					f.Int("size", 0, "New size in GB (volumes never shrink)")
					confirmFlag(f, "Enlarge it at the quoted price")
				},
				Run: func(c *Ctx) error {
					if c.Int("size") <= 0 {
						return usagef("--size (GB) is required")
					}
					return volumeUpdate(c, map[string]any{"size_gb": c.Int("size")}, "Volume %s is growing to %s GB.\n")
				},
			},
			{
				Name: "backups", Short: "List a volume's backups, or turn them on/off with --on/--off", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) {
					f.Bool("on", false, "Turn nightly backups on (billed per GB stored; needs --confirm)")
					f.Bool("off", false, "Turn backups off (the existing ones can no longer be restored)")
					confirmFlag(f, "With --on: accept the backup price")
				},
				Run: func(c *Ctx) error {
					if c.Bool("on") || c.Bool("off") {
						if c.Bool("on") && c.Bool("off") {
							return usagef("use --on or --off, not both")
						}
						return volumeUpdate(c, map[string]any{"backups": c.Bool("on")}, "Volume %s backups changed (%s GB).\n")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/hostwolf/volumes/"+pe(c.Arg(0))+"/backups", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, b := range list(d) {
						size := ""
						if n, ok := num(b, "bytes"); ok {
							size = bytesHuman(n)
						}
						rows = append(rows, []string{str(b, "id"), firstNonEmpty(str(b, "created_at"), str(b, "time")), size})
					}
					table(c, []string{"BACKUP", "TIME", "SIZE"}, rows)
					return nil
				},
			},
			{
				Name: "restore", Short: "Restore a volume backup into the volume or a new one; needs --confirm", Args: "<volume> <backup>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.String("target", "new", "same (newer files are removed) or new (a new billed volume)")
					confirmFlag(f, "Go ahead")
				},
				Run: func(c *Ctx) error {
					target := c.String("target")
					if target != "new" && target != "same" {
						return usagef("--target must be same or new")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := cl.Get("/hostwolf/volumes/"+pe(c.Arg(0)), nil)
					if err != nil {
						return err
					}
					if str(v, "server_uuid") == "" {
						return errors.New("this volume is detached: restore it in the console onto one of your servers")
					}
					return quoteThenDo(c, cl, Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(v, "server_uuid")) + "/volumes/" + pe(c.Arg(0)) + "/restore",
						Body: map[string]any{"backup_id": c.Arg(1), "target": target}, Headers: map[string]string{"Idempotency-Key": newUUID()}},
						func(d any) { c.Printf("Restore of %s started.\n", c.Arg(1)) })
				},
			},
			{
				Name: "delete", Aliases: []string{"rm"}, Short: "Delete a volume and its files; needs --confirm", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) { confirmFlag(f, "Really delete it and its files") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := cl.Get("/hostwolf/volumes/"+pe(c.Arg(0)), nil)
					if err != nil {
						return err
					}
					if err := needConfirm(c, fmt.Sprintf("delete volume %s (%s GB) and every file on it", c.Arg(0), str(v, "size_gb"))); err != nil {
						return err
					}
					path := "/hostwolf/volumes/" + pe(c.Arg(0))
					if str(v, "status") != "detached" && str(v, "server_uuid") != "" {
						path = "/hostwolf/servers/" + pe(str(v, "server_uuid")) + "/volumes/" + pe(c.Arg(0))
					}
					d, err := cl.Do(Req{Method: "DELETE", Path: path})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d.Data)
					}
					c.Printf("Volume %s is being deleted.\n", c.Arg(0))
					return nil
				},
			},
		},
	}
}

func volumeUpdate(c *Ctx, body map[string]any, done string) error {
	cl, err := c.apps()
	if err != nil {
		return err
	}
	v, err := cl.Get("/hostwolf/volumes/"+pe(c.Arg(0)), nil)
	if err != nil {
		return err
	}
	if str(v, "server_uuid") == "" {
		return errors.New("this volume is detached: attach it to a server first")
	}
	return quoteThenDo(c, cl, Req{Method: "PATCH", Path: "/hostwolf/servers/" + pe(str(v, "server_uuid")) + "/volumes/" + pe(c.Arg(0)), Body: body},
		func(d any) {
			// The answer still carries the current size while it grows: name the size asked for.
			size := str(d, "size_gb")
			if n, ok := body["size_gb"].(int); ok && n > 0 {
				size = strconv.Itoa(n)
			}
			c.Printf(done, c.Arg(0), size)
		})
}

// quoteThenDo sends a billed change. Without --confirm the API answers 422
// confirm_required with the price, which is printed (exit 3). With --confirm
// the request carries confirm: true.
func quoteThenDo(c *Ctx, cl *Client, r Req, done func(any)) error {
	body, _ := r.Body.(map[string]any)
	if body == nil {
		body = map[string]any{}
	}
	if c.Bool("confirm") {
		body["confirm"] = true
	}
	r.Body = body
	d, err := cl.Do(r)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.ConfirmRequired {
			if c.JSON {
				_ = printJSON(c, ae.Body)
				return &ExitError{Code: exitConfirm}
			}
			c.Printf("%s\n", ae.Message)
			if ae.Quote != nil {
				printQuote(c, ae.Quote)
			}
			return &ExitError{Code: exitConfirm, Msg: "Not done. Run the same command with --confirm to go ahead at this price."}
		}
		return err
	}
	if c.JSON {
		return printJSON(c, d.Data)
	}
	done(d.Data)
	return nil
}

func printQuote(c *Ctx, q map[string]any) {
	var pairs []string
	for _, k := range sortedKeys(q) {
		v := str(q, k)
		if f, ok := num(q, k); ok && strings.Contains(k, "hourly") {
			v = fmt.Sprintf("$%.4f", f)
		} else if strings.Contains(k, "price") || strings.HasSuffix(k, "_usd") {
			if m := money(q, k); m != "" {
				v = m
			}
		}
		pairs = append(pairs, "  "+strings.ReplaceAll(k, "_", " "), v)
	}
	kv(c, pairs...)
}
