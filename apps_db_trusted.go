package main

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// databases trusted-sources: the addresses that may connect to a database (its IP allowlist), on top of its password.
// The same two routes the API, the MCP tools and the docs have. The list is enforced on the database's servers; an empty
// list with team servers off opens the database to every address again.

const trustedPath = "/trusted-sources"

func appsDbTrustedSourcesCmd() *Command {
	return &Command{
		Name: "trusted-sources", Short: "Show, replace or clear the trusted sources of a database (its IP allowlist)", Default: "get",
		Long: `A database with trusted sources only takes connections from the addresses on its list (and, with
--allow-team-servers, from this team's own servers); every other address is refused before the password is
even asked. The list is enforced on the database's servers and stays after a restart, a move or a failover.
An empty list without --allow-team-servers is open: every address may connect, as for every database before
this was set. 'hostwolf apps databases trusted-sources' alone shows the list.`,
		Examples: []string{
			"hostwolf apps databases trusted-sources get shop-db",
			"hostwolf apps databases trusted-sources set shop-db --source 203.0.113.7 --source 198.51.100.0/24",
			"hostwolf apps databases trusted-sources set shop-db --source 203.0.113.7 --allow-team-servers",
			"hostwolf apps databases trusted-sources clear shop-db --confirm",
		},
		Sub: []*Command{dbTrustedSourcesGetCmd(), dbTrustedSourcesSetCmd(), dbTrustedSourcesClearCmd()},
	}
}

func dbTrustedSourcesGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show the trusted sources of a database and how far they are applied", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Shows the addresses that may connect, whether the team's own servers may, and how far the servers of the
database have the list: "applying" until every server confirmed it, "failed" with the reasons. A database
without a list is open.`,
		Examples: []string{"hostwolf apps databases trusted-sources get shop-db"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			v, err := cl.Get("/managed-databases/"+pe(str(db, "uuid"))+trustedPath, nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, v)
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			c.Printf("Trusted sources of %s\n", name)
			printTrustedSources(c, v)
			return nil
		},
	}
}

func dbTrustedSourcesSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Replace the trusted sources of a database (every other address is refused)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Replaces the whole list: only the addresses given with --source (an IP address or a CIDR range; repeat the
flag or separate them with commas) may connect, and with --allow-team-servers also this team's own servers.
Every client from another address is refused from then on, so a list that leaves out the address this command
is run from is refused: add it with --source, or pass --confirm-lockout to go ahead anyway (--caller-ip names
the address that must stay allowed when it is not the one this request comes from). The servers get the list
within a minute; 'trusted-sources get' shows how far they are. Nothing is sent without a --source or
--allow-team-servers (to open the database to every address again use 'trusted-sources clear').`,
		Examples: []string{
			"hostwolf apps databases trusted-sources set shop-db --source 203.0.113.7 --source 198.51.100.0/24,2001:db8::/48",
			"hostwolf apps databases trusted-sources set shop-db --source 203.0.113.7 --allow-team-servers",
		},
		Flags: func(f *flagSet) {
			f.Var(new(repeatable), "source", "An IP address or CIDR range that may connect (repeatable; a comma separates several)")
			f.Bool("allow-team-servers", false, "Also let this team's own servers (apps, VPS and database servers) connect")
			f.String("caller-ip", "", "The address that must stay allowed (default: the address this request comes from)")
			f.Bool("confirm-lockout", false, "Save a list that does not include the caller's address anyway")
		},
		Run: func(c *Ctx) error {
			sources, err := trustedSources(c)
			if err != nil {
				return err
			}
			team := c.Bool("allow-team-servers")
			if len(sources) == 0 && !team {
				return usagef("nothing to allow: pass --source (an IP address or CIDR range) and/or --allow-team-servers; to open the database to every address use 'hostwolf apps databases trusted-sources clear %s'", c.Arg(0))
			}
			body := map[string]any{"sources": sources, "allow_team_servers": team}
			if ip := c.String("caller-ip"); ip != "" {
				if _, err := netip.ParseAddr(ip); err != nil {
					return usagef("--caller-ip %q is not an IP address", ip)
				}
				body["caller_ip"] = ip
			}
			if c.Bool("confirm-lockout") {
				body["confirm_lockout"] = true
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PUT", Path: "/managed-databases/" + pe(str(db, "uuid")) + trustedPath, Body: body, Idempotent: true})
			if err != nil {
				return dbTrustedSourcesError(c, err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			c.Printf("Trusted sources of %s are replaced.\n", name)
			printTrustedSources(c, r.Data)
			return nil
		},
	}
}

func dbTrustedSourcesClearCmd() *Command {
	return &Command{
		Name: "clear", Short: "Remove the trusted sources so every address may connect again", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Sends an empty list without team servers: the database is open again and every address may connect (as for
every database before trusted sources were set). The password stays the only gate.`,
		Examples: []string{"hostwolf apps databases trusted-sources clear shop-db --confirm"},
		Flags:    func(f *flagSet) { confirmFlag(f, "Open the database to every address") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if err := needConfirm(c, "let every address connect to "+firstNonEmpty(str(db, "name"), str(db, "uuid"))+" (only the password then protects it)"); err != nil {
				return err
			}
			body := map[string]any{"sources": []string{}, "allow_team_servers": false}
			r, err := cl.Do(Req{Method: "PUT", Path: "/managed-databases/" + pe(str(db, "uuid")) + trustedPath, Body: body, Idempotent: true})
			if err != nil {
				return dbTrustedSourcesError(c, err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			c.Printf("Trusted sources of %s are cleared: every address may connect again.\n", name)
			printTrustedSources(c, r.Data)
			return nil
		},
	}
}

// trustedSources reads --source: repeatable, a comma separates several, the same entry goes out once, and every entry
// has to be an IP address or a CIDR range (the API refuses anything else; this catches it before anything is sent).
func trustedSources(c *Ctx) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, 16)
	for _, raw := range repeated(c, "source") {
		for _, s := range strings.Split(raw, ",") {
			s = strings.TrimSpace(s)
			if s == "" || seen[s] {
				continue
			}
			if !isAddrOrPrefix(s) {
				return nil, usagef("--source %q is not an IP address or CIDR range (for example 203.0.113.7 or 198.51.100.0/24)", s)
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func isAddrOrPrefix(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(s)
	return err == nil
}

// dbTrustedSourcesError relays the API's refusal of a change to the trusted sources. A list that would lock the caller
// out is the API's own guard (422 would_lock_out_caller): nothing was changed, and --confirm-lockout goes ahead.
func dbTrustedSourcesError(c *Ctx, err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	msg := strings.TrimSpace(ae.Message)
	if msg == ae.Code {
		msg = "" // the API sent the code alone (the message is then the code): the words come from here
	}
	switch {
	case ae.Status == 422 && ae.Code == "would_lock_out_caller":
		const own = "the list does not include the address this request comes from"
		if c.JSON {
			out := map[string]any{"changed": false, "confirm_lockout_required": true, "error": ae.Code, "excludes_caller": true, "message": firstNonEmpty(msg, "The list does not include the address this request comes from.")}
			if m, ok := ae.Body.(map[string]any); ok {
				for k, v := range m {
					if k != "error" {
						out[k] = v
					}
				}
			}
			if err := printJSON(c, out); err != nil {
				return err
			}
		}
		return &ExitError{Code: exitConfirm, Msg: "Not done, nothing was changed: " + firstNonEmpty(msg, own+" (so you would lock yourself out).") +
			"\nRun the same command again with --confirm-lockout to go ahead anyway, or add the address with --source (or name it with --caller-ip)."}
	case ae.Status == 422 && ae.Code == "trusted_sources_unavailable":
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + firstNonEmpty(msg, "trusted sources are not available for this database: its server cannot enforce a list (it does not run the Hostwolf agent).")}
	}
	return dbOpError(err)
}

// printTrustedSources shows the list, the switch for the team's own servers and how far the servers of the database have it.
func printTrustedSources(c *Ctx, v any) {
	sources := list(field(v, "sources"))
	team := boolean(v, "allow_team_servers")
	access := "restricted: only the sources below may connect"
	switch {
	case boolean(v, "open"):
		access = "open: every address may connect (the password is the only gate)"
	case team && len(sources) == 0:
		access = "restricted: only this team's servers may connect"
	case team:
		access = "restricted: the team's servers and the sources below may connect"
	}
	teamLine := "no"
	if team {
		teamLine = "yes (" + str(v, "team_server_count") + " in the team)"
	}
	status := str(v, "status")
	switch status {
	case "applying":
		status += " (the servers are getting the new list; read again in a moment)"
	case "failed":
		status += " (see the errors; set the sources again to retry)"
	}
	applied := ""
	if total, ok := num(v, "hosts_total"); ok && total > 0 {
		n, _ := num(v, "hosts_applied")
		applied = fmt.Sprintf("%d of %d servers", int64(n), int64(total))
	}
	var errs []string
	for _, e := range list(field(v, "errors")) {
		errs = append(errs, fmt.Sprint(e))
	}
	kv(c, "Access", access, "Team servers", teamLine, "Status", status, "Applied on", applied, "Errors", strings.Join(errs, ", "), "Updated", str(v, "updated_at"))
	if len(sources) == 0 {
		c.Printf("Sources: (none)\n")
		return
	}
	c.Printf("Sources:\n")
	rows := make([][]string, 0, len(sources))
	for _, s := range sources {
		rows = append(rows, []string{fmt.Sprint(s)})
	}
	table(c, []string{"SOURCE"}, rows)
}
