package main

import (
	"errors"
	"fmt"
	"strings"
)

// databases move: show the quote and the plan, then move with --confirm. A refusal (move_target_busy, growable_not_enabled,
// busy, no room…) is printed in the API's words and nothing is changed.

// dbMoveError relays the API's refusal of a quote or a move. move_target_busy keeps the API's "try again after HH:MM UTC".
func dbMoveError(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == "move_target_busy" {
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + strings.TrimSpace(ae.Message) + " Move it to a different server, or try again after the time given."}
	}
	return dbStorageError(err)
}

// moveTarget turns --to-server into a target: one of the team's database servers (own, by id), or an app server (included,
// by uuid or name). The catalog says which; an unknown value is refused here, before anything is sent.
func moveTarget(cl *Client, ref string) (map[string]any, error) {
	cat, err := cl.Get("/managed-databases/catalog", nil)
	if err != nil {
		return nil, dbMoveError(err)
	}
	for _, s := range list(field(cat, "database_servers")) {
		if ref == str(s, "server_id") || ref == str(s, "id") || (str(s, "name") != "" && ref == str(s, "name")) {
			return map[string]any{"kind": "own", "server_id": firstNonEmpty(str(s, "server_id"), str(s, "id"))}, nil
		}
	}
	for _, s := range list(field(cat, "app_servers")) {
		if ref == str(s, "server_uuid") || (str(s, "name") != "" && ref == str(s, "name")) {
			return map[string]any{"kind": "included", "server_uuid": str(s, "server_uuid")}, nil
		}
	}
	return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Not done, nothing was changed: %q is not one of your servers a database can run on. See 'hostwolf apps databases catalog' (database servers by id, app servers by uuid or name).", ref)}
}

func printMovePlan(c *Ctx, db any, target map[string]any, q any, storage string, growMax int) {
	quote := field(q, "quote")
	cur := firstNonEmpty(str(quote, "currency"), str(q, "currency"), "USD")
	to := firstNonEmpty(str(target, "server_id"), str(target, "server_uuid"))
	rows := []string{"  Database", firstNonEmpty(str(db, "name"), str(db, "uuid")), "  Move to", to + " (" + str(target, "kind") + " server)"}
	if _, ok := num(quote, "server_monthly_price"); ok {
		if v, _ := num(quote, "server_monthly_price"); v > 0 {
			rows = append(rows, "  Server", cents(quote, "server_monthly_price")+" "+cur+" a month")
		} else {
			rows = append(rows, "  Server", "nothing extra (a server you already have)")
		}
		if v, _ := num(quote, "storage_monthly_price"); v > 0 {
			rows = append(rows, "  Storage price", fmt.Sprintf("%s %s a month at its start size of %s GB (billed for the GB it has)", cents(quote, "storage_monthly_price"), cur, str(quote, "storage_start_gb")))
		}
		rows = append(rows, "  Total", cents(quote, "monthly_price")+" "+cur+" a month")
	} else if v, _ := num(quote, "monthly_price"); v > 0 {
		rows = append(rows, "  Price", cents(quote, "monthly_price")+" "+cur+" a month")
	} else {
		rows = append(rows, "  Price", "nothing extra (a server you already have)")
	}
	switch storage {
	case "growable":
		rows = append(rows, "  Storage", fmt.Sprintf("grows automatically, limit %d GB (billed for the GB it has)", growMax))
	case "disk":
		rows = append(rows, "  Storage", "back onto the server's disk")
	}
	if str(q, "execution_mode") == "paused" {
		rows = append(rows, "  Writes", "paused while the data is copied: "+downtimeText(q))
		if v := str(q, "live_blocker"); v != "" {
			rows = append(rows, "  Why paused", v)
		}
	} else {
		rows = append(rows, "  Writes", "the data is copied while the database keeps running; at the switch they pause "+firstNonEmpty(str(q, "estimated_write_pause"), "briefly"))
	}
	if b, _ := field(q, "preparation_restart_required").(bool); b {
		rows = append(rows, "  Restart", "the database restarts once before the copy (up to "+firstNonEmpty(str(q, "preparation_restart_seconds"), "60")+" s)")
	}
	kv(c, rows...)
}

func dbMoveCmd() *Command {
	return &Command{
		Name: "move", Short: "Move a database to another server (shows the quote and the plan; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Moves a database to one of your database servers (by id, see 'databases catalog') or to one of your
app servers (by uuid or name). The connection URL does not change. Without --confirm it shows the
price and the plan and changes nothing.

At the switch expect about 3 to 5 seconds of connection errors: have your client retry connection
errors for about 5 seconds. A move back to the server it just left is refused for 15 minutes
(move_target_busy: "try again after HH:MM UTC"). If the new server cannot be prepared, the move
fails before any data is copied and the database is untouched.

--storage growable (with --grow-max-gb) moves onto storage that grows automatically; --storage disk
moves back onto the server's disk. Without --storage the storage stays as it is.`,
		Examples: []string{"hostwolf apps databases move shop-db --to-server db-1", "hostwolf apps databases move shop-db --to-server db-1 --storage growable --grow-max-gb 100 --confirm"},
		Flags: func(f *flagSet) {
			f.String("to-server", "", "The server to move to: a database server id, or an app server uuid or name")
			f.String("storage", "", "disk or growable (default: the storage stays as it is)")
			f.Int("grow-max-gb", 0, "With --storage growable: the limit it may grow to, 10 to 1000")
			f.Bool("paused", false, "Accept a paused move when the quote says one is needed (writes stop while the data is copied)")
			confirmFlag(f, "Move the database")
			f.String("idempotency-key", "", "Reuse on retries so one move never runs twice")
		},
		Run: func(c *Ctx) error {
			to := c.String("to-server")
			if to == "" {
				return usagef("--to-server is required")
			}
			storage := strings.ToLower(c.String("storage"))
			switch storage {
			case "", "disk":
				if c.IsSet("grow-max-gb") {
					return usagef("--grow-max-gb is only for --storage growable")
				}
			case "growable":
				if m := c.Int("grow-max-gb"); m < 10 || m > 1000 {
					return usagef("--grow-max-gb is required with --storage growable (10 to 1000)")
				}
			default:
				return usagef("--storage must be disk or growable")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			target, err := moveTarget(cl, to)
			if err != nil {
				return err
			}
			if storage != "" {
				target["storage"] = storage
				if storage == "growable" {
					target["grow_max_gb"] = c.Int("grow-max-gb")
				}
			}
			base := "/managed-databases/" + pe(str(db, "uuid"))
			q, err := cl.Send("POST", base+"/move-quote", map[string]any{"target": target})
			if err != nil {
				return dbMoveError(err)
			}
			paused := str(q, "execution_mode") == "paused"
			needPaused := paused || field(q, "paused_confirmation_required") == true
			if !c.Bool("confirm") {
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "quote": q}); err != nil {
						return err
					}
				} else {
					printMovePlan(c, db, target, q, storage, c.Int("grow-max-gb"))
				}
				extra := ""
				if needPaused {
					extra = " --paused"
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would move the database; the connection URL stays the same and clients should retry connection errors for about 5 seconds at the switch.\nRun the same command again with --confirm" + extra + " to go ahead."}
			}
			if needPaused && !c.Bool("paused") {
				if !c.JSON {
					printMovePlan(c, db, target, q, storage, c.Int("grow-max-gb"))
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done: this move pauses writes while the data is copied.\nRun the same command again with --confirm --paused to accept that."}
			}
			body := map[string]any{"target": target, "confirm": true}
			if v := field(field(q, "quote"), "monthly_price"); v != nil {
				body["expected_monthly_price"] = v
			}
			if needPaused {
				body["execution_mode"] = "paused"
			}
			r, err := cl.Do(Req{Method: "POST", Path: base + "/move", Body: body, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbMoveError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println(firstNonEmpty(str(r.Data, "message"), "The move has started."))
			kv(c, "Operation", str(r.Data, "operation_id"))
			c.Println("At the switch expect about 3 to 5 seconds of connection errors: retry connection errors for about 5 seconds. The connection URL does not change.")
			c.Printf("Follow it: hostwolf apps databases get %s\n", str(db, "uuid"))
			return nil
		},
	}
}
