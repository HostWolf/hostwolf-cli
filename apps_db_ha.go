package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// databases ha / enable-ha / switchover: show the servers behind a database with high availability, turn it on
// with the price shown first, and make another server the leader. A refusal is printed in the API's words and
// nothing is ordered or changed.

// nowFn is swapped in tests, like sleepFn.
var nowFn = time.Now

// haWait bounds --wait: two servers are ordered and a replica is copied from a backup before the cluster is ready.
const haWait = 20 * time.Minute

// haEventLines is how many cluster events printHa shows.
const haEventLines = 5

// haEnded are the cluster statuses that never become ready by themselves.
var haEnded = []string{"failed", "deleted", "deleting", "suspended", "unavailable"}

// haError relays the API's refusal of a quote, the turn-on or a switchover: nothing was ordered or changed.
func haError(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.Status {
	case 403, 404, 409, 422, 429:
		msg := strings.TrimSpace(ae.Message)
		switch {
		case ae.Code == "busy":
			msg += " Wait until the database shows ready."
		case ae.Status == 403 && ae.Code == "" && strings.Contains(msg, "billing"):
			msg += " Turning on high availability adds two servers, so the token needs the Billing permission as well as Write."
		case ae.Status == 403 && ae.Code == "":
			msg += " This token cannot change things: turning on high availability and moving the leader need a token with the Write permission (the quote works read-only)."
		case ae.Status == 429 && ae.RetryAfter > 0:
			msg += fmt.Sprintf(" Try again in %d s.", ae.RetryAfter)
		}
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + msg}
	}
	return err
}

// haCurrency is the money the quote is in.
func haCurrency(q any) string {
	return firstNonEmpty(str(q, "currency"), "USD")
}

// printHaPlan shows what turning on high availability costs, before anything is ordered.
func printHaPlan(c *Ctx, db any, q any) {
	cur := haCurrency(q)
	rows := []string{"  Database", firstNonEmpty(str(db, "name"), str(db, "uuid")), "  Engine", str(q, "engine"), "  City", str(q, "city")}
	if _, ok := num(q, "monthly_price"); ok {
		n, _ := num(q, "new_servers")
		rows = append(rows,
			"  Price now", cents(q, "monthly_price")+" "+cur+" a month (its server)",
			"  New servers", fmt.Sprintf("%d x %s %s a month (two more of the same size, each with a full copy)", int(n), cents(q, "new_monthly_price"), cur),
			"  Extra", cents(q, "extra_monthly_price")+" "+cur+" a month",
			"  Total", cents(q, "total_monthly_price")+" "+cur+" a month",
			"  Billed", "the new servers only once high availability is ready",
		)
	}
	rows = append(rows, "  Connections", "the URL stays the same; a final safety backup is taken first")
	kv(c, rows...)
}

// printHa shows the cluster: its state, the leader, each server, and the latest leader changes.
func printHa(c *Ctx, db any, ha any) {
	kv(c,
		"Database", firstNonEmpty(str(db, "name"), str(db, "uuid")),
		"Status", str(ha, "status"),
		"Step", str(ha, "step"),
		"Leader", str(ha, "leader"),
		"Size", str(ha, "size"),
		"City", str(ha, "city"),
		"Error", str(ha, "error_code"),
	)
	var rows [][]string
	for _, m := range list(field(ha, "members")) {
		holds := "not known yet"
		switch s := field(m, "synchronous").(type) {
		case bool:
			if s {
				holds = "yes"
			} else {
				holds = "no (it may be behind)"
			}
		}
		rows = append(rows, []string{str(m, "server_id"), firstNonEmpty(str(m, "role"), "unknown"), str(m, "status"), holds, str(m, "read_hostname")})
	}
	if len(rows) > 0 {
		c.Println("Servers:")
		table(c, []string{"SERVER", "ROLE", "STATUS", "HAS EVERY WRITE", "READ-ONLY HOST"}, rows)
	}
	events := list(field(ha, "events"))
	if len(events) > haEventLines {
		events = events[len(events)-haEventLines:]
	}
	if len(events) > 0 {
		c.Println("Latest events:")
		for _, e := range events {
			from, to := str(e, "from"), str(e, "to")
			switch {
			case from != "" && to != "":
				c.Printf("  %s  %s: %s to %s\n", str(e, "at"), str(e, "type"), from, to)
			case to != "":
				c.Printf("  %s  %s: %s\n", str(e, "at"), str(e, "type"), to)
			default:
				c.Printf("  %s  %s\n", str(e, "at"), str(e, "type"))
			}
		}
	}
	if str(ha, "status") == "ready" && str(ha, "leader") != "" {
		c.Println("The connection URL does not change: every server answers at it and forwards to the leader.")
	}
}

// waitHa polls the cluster until high availability is ready. A status that never becomes ready, or a wait past
// 20 minutes, is an error that names the status.
func waitHa(c *Ctx, cl *Client, uuid string) (any, error) {
	deadline := nowFn().Add(haWait)
	for {
		ha, err := cl.Get("/managed-databases/"+pe(uuid)+"/ha", nil)
		if err != nil {
			return nil, haError(err)
		}
		status := str(ha, "status")
		if status == "ready" {
			return ha, nil
		}
		for _, ended := range haEnded {
			if status == ended {
				msg := "Error: high availability of " + uuid + " is " + status
				if code := str(ha, "error_code"); code != "" {
					msg += " (" + code + ")"
				}
				return nil, &ExitError{Code: exitError, Msg: msg + ". See 'hostwolf apps databases ha " + uuid + "'."}
			}
		}
		if nowFn().After(deadline) {
			return nil, &ExitError{Code: exitError, Msg: "Error: high availability of " + uuid + " is still " + status + " after 20 minutes. See 'hostwolf apps databases ha " + uuid + "'."}
		}
		cl.Sleep(10 * time.Second)
	}
}

func dbHaCmd() *Command {
	return &Command{
		Name: "ha", Short: "Show the servers of a database with high availability: the leader, the replicas and the latest leader changes", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Shows a database that has high availability (three servers): its status, which server is the leader,
which replica has every confirmed write, and the latest leader changes. A database without high availability
answers "does not have high availability" (exit 5).`,
		Examples: []string{"hostwolf apps databases ha shop-db"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			ha, err := cl.Get("/managed-databases/"+pe(str(db, "uuid"))+"/ha", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, ha)
			}
			printHa(c, db, ha)
			return nil
		},
	}
}

func dbEnableHaCmd() *Command {
	return &Command{
		Name: "enable-ha", Short: "Turn on high availability: two more servers of the same size (shows the price; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Adds two more database servers of the same size in the same city; each keeps a full copy of the database
and the connection URL stays the same. If the leader fails, a server that has every confirmed write takes over
automatically, usually within 30 to 60 seconds: your app must reconnect and retry. If two servers are down at
the same time, writes pause rather than risk losing data.

The database must be ready and the only database on its own server (Postgres needs version 16). The quote
says when it is not possible, and why.

A Postgres 17 database cannot be converted: the answer is 422 ha_requires_postgres_16 and nothing is ordered.
Create a new Postgres 16 database with high availability (hostwolf apps databases create --engine postgres
--version 16 --db-server <empty database server>, then enable-ha on it), then move your data into it with a
backup and restore, or with pg_dump and pg_restore. A final safety backup is taken first. The new servers are billed only
once high availability is ready.`,
		Examples: []string{"hostwolf apps databases enable-ha shop-db", "hostwolf apps databases enable-ha shop-db --confirm --wait"},
		Flags: func(f *flagSet) {
			confirmFlag(f, "Turn on high availability")
			f.Bool("wait", false, "Wait until high availability is ready (up to 20 minutes) and show its servers")
			f.String("idempotency-key", "", "Reuse on retries so the two servers are never ordered twice")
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
			uuid := str(db, "uuid")
			base := "/managed-databases/" + pe(uuid)
			q, err := cl.Get(base+"/ha-quote", nil)
			if err != nil {
				return haError(err)
			}
			if !c.Bool("confirm") {
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "quote": q}); err != nil {
						return err
					}
				} else {
					printHaPlan(c, db, q)
				}
				return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: this would turn on high availability for %s: two more servers of the same size are added in %s, for %s %s a month extra (%s %s a month in total). The connection URL stays the same.\nRun the same command again with --confirm to go ahead.",
					firstNonEmpty(str(db, "name"), uuid), str(q, "city"), cents(q, "extra_monthly_price"), haCurrency(q), cents(q, "total_monthly_price"), haCurrency(q))}
			}
			body := map[string]any{"confirm": true}
			if v := field(q, "total_monthly_price"); v != nil {
				body["expected_total_price"] = v
			}
			r, err := cl.Do(Req{Method: "POST", Path: base + "/ha", Body: body, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return haError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println(firstNonEmpty(str(r.Data, "message"), "High availability is being turned on."))
			if !c.Bool("wait") {
				c.Printf("Follow it: hostwolf apps databases ha %s (--wait here waits until it is ready)\n", firstNonEmpty(str(db, "name"), uuid))
				return nil
			}
			ha, err := waitHa(c, cl, uuid)
			if err != nil {
				return err
			}
			printHa(c, db, ha)
			return nil
		},
	}
}

// switchoverCandidate turns --to into the server_id of a member that can take over, refusing here, before
// anything is sent. The API checks the same rules against the live cluster.
// A request for the server that leads now is not an error: the API answers it as done, so leads is true and nothing is sent.
func switchoverCandidate(ha any, ref string) (id string, leads bool, err error) {
	if caps := field(ha, "capabilities"); caps != nil && !boolean(caps, "switchover") {
		return "", false, &ExitError{Code: exitError, Msg: "Not done, nothing was changed: this kind of database cannot change its leader this way."}
	}
	for _, m := range list(field(ha, "members")) {
		id := str(m, "server_id")
		if id != ref && str(m, "read_hostname") != ref {
			continue
		}
		switch {
		case id == str(ha, "leader"):
			return id, true, nil
		case str(m, "status") != "ready":
			return "", false, &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + id + " is " + firstNonEmpty(str(m, "status"), "not ready") + " right now, so it cannot take over."}
		case field(m, "synchronous") == false:
			return "", false, &ExitError{Code: exitError, Msg: "Not done, nothing was changed: only a replica that has every confirmed write can take over without data loss, and " + id + " may be behind."}
		}
		return id, false, nil
	}
	var ids []string
	for _, m := range list(field(ha, "members")) {
		ids = append(ids, str(m, "server_id"))
	}
	return "", false, &ExitError{Code: exitError, Msg: fmt.Sprintf("Not done, nothing was changed: %q is not one of its servers (%s). See 'hostwolf apps databases ha'.", ref, strings.Join(ids, ", "))}
}

func dbSwitchoverCmd() *Command {
	return &Command{
		Name: "switchover", Aliases: []string{"make-leader"}, Short: "Make another server of a database with high availability the leader (open connections close; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Moves the leader of a database with high availability to one of its other servers (by server id, see
'databases ha'). Only a replica that has every confirmed write and is ready can take over. The database keeps
working and the connection URL stays the same; open connections are closed, so your app must reconnect. A move
of the leader while another change is running on the database is refused.`,
		Examples: []string{"hostwolf apps databases switchover shop-db --to srv_xxx", "hostwolf apps databases make-leader shop-db --to srv_xxx --confirm"},
		Flags: func(f *flagSet) {
			f.String("to", "", "The server to make the leader: its server id (see 'databases ha')")
			confirmFlag(f, "Move the leader")
			f.String("idempotency-key", "", "Reuse on retries so the leader is never moved twice")
		},
		Run: func(c *Ctx) error {
			to := c.String("to")
			if to == "" {
				return usagef("--to is required")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			base := "/managed-databases/" + pe(str(db, "uuid"))
			ha, err := cl.Get(base+"/ha", nil)
			if err != nil {
				return haError(err)
			}
			candidate, leads, err := switchoverCandidate(ha, to)
			if err != nil {
				return err
			}
			if leads {
				if c.JSON {
					return printJSON(c, map[string]any{"message": candidate + " is the leader now.", "ha": ha})
				}
				c.Printf("%s is the leader now.\n", candidate)
				return nil
			}
			if str(ha, "status") != "ready" {
				return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: another change is running on this database (" + firstNonEmpty(str(ha, "status"), str(ha, "step")) + "). Try again when it has finished."}
			}
			if !c.Bool("confirm") {
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "candidate": candidate, "ha": ha}); err != nil {
						return err
					}
				} else {
					c.Printf("Leader now: %s\nLeader after: %s\n", str(ha, "leader"), candidate)
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would make " + candidate + " the leader of " + firstNonEmpty(str(db, "name"), str(db, "uuid")) + ". Open connections are closed, and your app must reconnect.\nRun the same command again with --confirm to go ahead."}
			}
			r, err := cl.Do(Req{Method: "POST", Path: base + "/ha/switchover", Body: map[string]any{"candidate": candidate, "confirm": true}, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return haError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			after := field(r.Data, "ha")
			if candidate == str(after, "leader") {
				c.Printf("%s is the leader now.\n", candidate)
			} else {
				c.Printf("The leader is moving to %s (it is %s now). The connection URL does not change.\n", candidate, firstNonEmpty(str(after, "leader"), "changing"))
			}
			if list(field(after, "members")) != nil {
				printHa(c, db, after)
			}
			return nil
		},
	}
}
