package main

import (
	"errors"
	"fmt"
	"strings"
)

// databases create --new-server, rotate-password and restart. A refusal is printed in the API's words and nothing is changed.

// dbOpError relays the API's refusal of a password reset, a restart or an order with a database: nothing was changed.
func dbOpError(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.Status {
	case 402, 403, 404, 409, 422, 429, 503:
		msg := strings.TrimSpace(ae.Message)
		switch {
		case ae.Status == 402:
			if m, ok := ae.Body.(map[string]any); ok {
				if v := str(m, "top_up_url"); v != "" {
					msg += " Add credit: " + v
				}
			}
		case ae.Code == "busy":
			msg += " Wait until the database shows ready."
		case ae.Status == 403 && ae.Code == "" && strings.Contains(msg, "billing"):
			msg += " Ordering a server needs a token with the Billing permission as well as Write."
		case ae.Status == 403 && ae.Code == "":
			msg += " This token cannot change things: it needs the Write permission."
		case ae.Status == 429 && ae.RetryAfter > 0:
			msg += fmt.Sprintf(" Try again in %d s.", ae.RetryAfter)
		}
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + msg}
	}
	return err
}

// newServerBody checks --new-server, --size and --city and returns the placement, or nil when the database goes on a server of yours.
func newServerPlacement(c *Ctx) (map[string]any, error) {
	size, city := strings.ToLower(c.String("size")), c.String("city")
	if !c.Bool("new-server") {
		if size != "" || city != "" {
			return nil, usagef("--size and --city are only for --new-server")
		}
		return nil, nil
	}
	if c.String("server") != "" || c.String("db-server") != "" {
		return nil, usagef("--new-server orders a database server together with the database: do not pass --server or --db-server")
	}
	if size == "" || city == "" {
		return nil, usagef("--new-server needs --size (s, m, l, xl, ds, dm, dl or dxl) and --city: see 'hostwolf apps databases catalog'")
	}
	if !validServerSize(size) {
		return nil, usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
	}
	if s := strings.ToLower(c.String("storage")); s == "growable" {
		return nil, usagef("--storage growable is not available with --new-server: create the database on the server's disk, then move it to growable storage")
	}
	return map[string]any{"kind": "new", "size": size, "city": strings.ToLower(city)}, nil
}

// validServerSize: the eight server sizes, shared s, m, l, xl and dedicated ds, dm, dl, dxl (4, 8, 16, 32 GB RAM).
func validServerSize(size string) bool {
	switch size {
	case "s", "m", "l", "xl", "ds", "dm", "dl", "dxl":
		return true
	}
	return false
}

// dbCityName is the city as people write it ("Amsterdam"), from the database server catalog; a city the catalog does not list is the key made readable.
func dbCityName(cl *Client, key string) string {
	if cl != nil {
		if d, err := cl.Get("/managed-databases/catalog", nil); err == nil {
			for _, o := range list(field(d, "database_server_options")) {
				if str(o, "city") == key && str(o, "name") != "" {
					return str(o, "name")
				}
			}
		}
	}
	words := strings.Fields(strings.ReplaceAll(key, "-", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// printNewServerPlan shows the price of the database server that is ordered with the database.
func printNewServerPlan(c *Ctx, cl *Client, q map[string]any) {
	cur := firstNonEmpty(str(q, "currency"), "USD")
	kv(c,
		"  Database server", firstNonEmpty(strings.ToUpper(str(q, "size")), "?")+" in "+dbCityName(cl, str(q, "city")),
		"  Server price", cents(q, "monthly_price")+" "+cur+" a month ("+str(q, "hourly_price")+" an hour)",
		"  The database", "free on it",
		"  Paid from", "your account credit, from the moment the server is ready",
	)
}

// createOnNewServer orders a database with a new database server: the quote first (nothing is created without
// confirm), then, with --confirm, the same request with confirm and the quoted price.
func createOnNewServer(c *Ctx, cl *Client, body map[string]any, key string) (any, error) {
	req := Req{Method: "POST", Path: "/managed-databases", Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true}
	req.Body = body
	r, err := cl.Do(req)
	var ae *APIError
	if err == nil {
		return r.Data, nil // already created with this key
	}
	if !errors.As(err, &ae) || !ae.ConfirmRequired {
		return nil, dbOpError(err)
	}
	if !c.Bool("confirm") {
		if c.JSON {
			if e := printJSON(c, map[string]any{"created": false, "confirm_required": true, "quote": ae.Quote}); e != nil {
				return nil, e
			}
		} else {
			printNewServerPlan(c, cl, ae.Quote)
		}
		return nil, &ExitError{Code: exitConfirm, Msg: "Not done: this would order the database server and create the database on it, paid from your account credit.\nRun the same command again with --confirm to go ahead."}
	}
	confirmed := map[string]any{}
	for k, v := range body {
		confirmed[k] = v
	}
	confirmed["confirm"] = true
	if v := field(ae.Quote, "monthly_price"); v != nil {
		confirmed["expected_monthly_price"] = v
	}
	req.Body = confirmed
	r, err = cl.Do(req)
	if err != nil {
		return nil, dbOpError(err)
	}
	return r.Data, nil
}

// printDatabaseUsage shows the measured disk and connection use of a database; nothing when it is not known.
func printDatabaseUsage(c *Ctx, x any) {
	u := field(x, "usage")
	if u == nil {
		return
	}
	var pairs []string
	if p, ok := num(u, "disk_used_percent"); ok {
		text := fmt.Sprintf("%g%%", p)
		if used, ok := num(u, "disk_used_bytes"); ok {
			if total, ok := num(u, "disk_total_bytes"); ok {
				text += fmt.Sprintf(" (%s of %s)", bytesHuman(used), bytesHuman(total))
			}
		}
		pairs = append(pairs, "Disk used", text)
	}
	if n, ok := num(u, "connections"); ok {
		text := fmt.Sprintf("%d", int(n))
		if m, ok := num(u, "max_connections"); ok {
			text += fmt.Sprintf(" of %d", int(m))
		}
		pairs = append(pairs, "Connections", text)
	}
	if len(pairs) > 0 {
		pairs = append(pairs, "Measured", str(u, "measured_at"))
		kv(c, pairs...)
	}
}

// printDatabaseServerOptions lists the database servers that can be ordered together with a database.
func printDatabaseServerOptions(c *Ctx, cat any) {
	var rows [][]string
	for _, city := range list(field(cat, "database_server_options")) {
		for _, s := range list(field(city, "sizes")) {
			rows = append(rows, []string{str(city, "city"), strings.ToUpper(str(s, "size")), str(s, "cpu"), str(s, "ram_mb") + " MB", str(s, "disk_gb") + " GB", cents(s, "monthly_price") + " " + firstNonEmpty(str(s, "currency"), "USD")})
		}
	}
	if len(rows) > 0 {
		c.Printf("\nDatabase servers you can order with a database (databases create --new-server --size S --city CITY; the database is free on it):\n")
		table(c, []string{"CITY", "SIZE", "CPU", "RAM", "DISK", "PER MONTH"}, rows)
	}
	if v := list(field(cat, "ha_postgres_versions")); len(v) > 0 {
		var vs []string
		for _, x := range v {
			vs = append(vs, fmt.Sprint(x))
		}
		c.Printf("\nHigh availability needs Postgres %s; new Postgres databases default to 17 (create with --version 16 to get high availability).\n", strings.Join(vs, ", "))
	}
}

func printAppsToRedeploy(c *Ctx, d any) {
	apps := list(field(d, "apps_to_redeploy"))
	if len(apps) == 0 {
		return
	}
	c.Println("Redeploy these apps so they use the new password:")
	for _, a := range apps {
		var keys []string
		for _, k := range list(field(a, "keys")) {
			keys = append(keys, fmt.Sprint(k))
		}
		c.Printf("  %s (%s)  %s\n", str(a, "name"), str(a, "uuid"), strings.Join(keys, ", "))
	}
	c.Println("An app that holds its own copy of the URL must be updated by you: read the new one with 'hostwolf apps databases connection'.")
}

func dbRotatePasswordCmd() *Command {
	return &Command{
		Name: "rotate-password", Aliases: []string{"reset-password"}, Short: "Change the database password (the database keeps running; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Changes the password of the database. It keeps running; the user name, host and port stay the same. The new
password is never printed here: read it with 'databases connection --show-password'. Apps you attached with
'databases attach' get the new password in their saved variables once the reset has finished; they need a
redeploy to read it, and the answer lists them. Apps that hold their own copy of the URL are yours to update.
Not for databases with high availability yet.`,
		Examples: []string{"hostwolf apps databases rotate-password shop-db", "hostwolf apps databases rotate-password shop-db --confirm"},
		Flags: func(f *flagSet) {
			confirmFlag(f, "Change the password")
			f.String("idempotency-key", "", "Reuse on retries so the password is never changed twice")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if !c.Bool("confirm") {
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would change the password of " + firstNonEmpty(str(db, "name"), str(db, "uuid")) + ". Apps that use the old password stop connecting until they are redeployed (apps saved with 'databases attach' get the new one).\nRun the same command again with --confirm to go ahead."}
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/rotate-password", Body: map[string]any{"confirm": true}, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbOpError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println(firstNonEmpty(str(r.Data, "message"), "The password is being changed."))
			kv(c, "Operation", str(r.Data, "operation_id"))
			printAppsToRedeploy(c, r.Data)
			c.Printf("Follow it: hostwolf apps databases get %s\n", str(db, "uuid"))
			return nil
		},
	}
}

func dbRestartCmd() *Command {
	return &Command{
		Name: "restart", Short: "Restart the database engine on the same data (a short outage; needs a token with the deploy ability; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Restarts the database engine on the same data. The database is unavailable for a short while (about half a
minute to a few minutes); its status shows ready again when it is back. Not for databases with high
availability yet.`,
		Examples: []string{"hostwolf apps databases restart shop-db --confirm"},
		Flags: func(f *flagSet) {
			confirmFlag(f, "Restart the database")
			f.String("idempotency-key", "", "Reuse on retries so it restarts only once")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if !c.Bool("confirm") {
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would restart " + firstNonEmpty(str(db, "name"), str(db, "uuid")) + "; it is unavailable for a short while (about half a minute to a few minutes).\nRun the same command again with --confirm to go ahead."}
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/restart", Body: map[string]any{"confirm": true}, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbOpError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println(firstNonEmpty(str(r.Data, "message"), "The database is restarting."))
			kv(c, "Operation", str(r.Data, "operation_id"))
			c.Printf("Follow it: hostwolf apps databases get %s\n", str(db, "uuid"))
			return nil
		},
	}
}
