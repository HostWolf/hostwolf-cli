package main

import (
	"fmt"
	"regexp"
	"time"
)

// databases restore-window / restore-to-time: restore a PostgreSQL database to a point in time, into a new database next
// to it or in place over it. The same two routes the API, the MCP tools and the docs have.

var pitrKeyRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func dbRestoreWindowCmd() *Command {
	return &Command{
		Name: "restore-window", Short: "Show the earliest and latest time a database can be restored to", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Shows whether a point-in-time restore is possible for this database and, when it is, the earliest and the
latest time (UTC) you can restore to with 'databases restore-to-time'. Only a standalone PostgreSQL database on
your own database server can be restored to a time; for anything else the reason is shown.`,
		Examples: []string{"hostwolf apps databases restore-window shop-db"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			w, err := cl.Get("/managed-databases/"+pe(str(db, "uuid"))+"/restore-window", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, w)
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			if ok, _ := field(w, "supported").(bool); !ok {
				c.Printf("%s cannot be restored to a time: %s\n", name, firstNonEmpty(str(w, "reason"), "not supported for this database."))
				return nil
			}
			kv(c, "Database", name, "Earliest", str(w, "earliest"), "Latest", str(w, "latest"))
			return nil
		},
	}
}

func dbRestoreToTimeCmd() *Command {
	return &Command{
		Name: "restore-to-time", Short: "Restore a PostgreSQL database to a point in time (a new database by default; --in-place replaces this one)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Restores to --time (UTC, RFC 3339, for example 2026-11-28T09:00:00Z; inside 'databases restore-window').
By default a new database is made next to this one (same database server and size, billed like any database);
--name chooses its name (letters, digits and underscores, stored in lowercase; any other character is refused).
With --in-place the data of this database is replaced after a safety copy is taken, and the data stays as it
was if the restore fails: add --confirm. The answer names the operation; the database shows its status in
'databases list' (a new database appears as creating). The idempotency key must be a UUID; reuse it on retries.`,
		Examples: []string{"hostwolf apps databases restore-to-time shop-db --time 2026-11-28T09:00:00Z --name shop_db_before_bug", "hostwolf apps databases restore-to-time shop-db --time 2026-11-28T09:00:00Z --in-place --confirm"},
		Flags: func(f *flagSet) {
			f.String("time", "", "The time to restore to (UTC, RFC 3339), inside 'databases restore-window'")
			f.String("name", "", "Name of the new database (lowercase letters, digits, underscores; another name is refused and the answer names the one to use; not with --in-place)")
			f.Bool("in-place", false, "Replace the data of this database instead of making a new one (needs --confirm)")
			confirmFlag(f, "Replace the data of this database (with --in-place)")
			f.String("idempotency-key", "", "A UUID; reuse on retries so the restore is never started twice")
		},
		Run: func(c *Ctx) error {
			at := c.String("time")
			if at == "" {
				return usagef("--time is required (UTC, RFC 3339, for example 2026-11-28T09:00:00Z)")
			}
			if _, err := time.Parse(time.RFC3339, at); err != nil {
				return usagef("--time %q is not an RFC 3339 time such as 2026-11-28T09:00:00Z", at)
			}
			inPlace := c.Bool("in-place")
			if inPlace && c.String("name") != "" {
				return usagef("--name is for a new database; an in-place restore keeps this database's name")
			}
			key := firstNonEmpty(c.String("idempotency-key"), newUUID())
			if !pitrKeyRe.MatchString(key) {
				return usagef("--idempotency-key must be a UUID")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			body := map[string]any{"target_time": at, "target": "new"}
			if inPlace {
				if !c.Bool("confirm") {
					if c.JSON {
						if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "target": "in_place", "target_time": at}); err != nil {
							return err
						}
						return &ExitError{Code: exitConfirm, Msg: "Nothing was changed. Run the same command with --confirm to go ahead."}
					}
					return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: this replaces the data of %s with its state at %s. A safety copy is taken first and the data stays as it was if the restore fails.\nRun the same command again with --confirm to go ahead.", name, at)}
				}
				body["target"], body["confirm"] = "in_place", true
			} else if n := c.String("name"); n != "" {
				body["name"] = n
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/restore-to-time", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			target := field(r.Data, "database")
			if inPlace {
				c.Printf("Restoring %s to %s in place.\n", name, at)
			} else {
				c.Printf("Restoring %s to %s into the new database %s.\n", name, at, firstNonEmpty(str(target, "name"), str(target, "uuid")))
			}
			if op := str(r.Data, "operation_id"); op != "" {
				c.Printf("Operation: %s (watch the status in 'hostwolf apps databases list')\n", op)
			}
			return nil
		},
	}
}
