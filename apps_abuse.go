package main

import (
	"net/url"
	"strings"
)

func appsAbuseCmd() *Command {
	return &Command{
		Name: "abuse", Short: "Abuse reports about your servers and abuse notices about your slices", Default: "list",
		Long: `A report names the address that sent the traffic. An open case has a deadline.
Resolve it before then and the server stays running. Say what you did: that text is kept
so the report can be answered. If the deadline passes, the server is powered off and locked.
A notice about a slice (scope slice) has a deadline that never moves: answer it once with
"ack" before then and the slice keeps running; otherwise it is stopped (its volumes stay).`,
		Sub: []*Command{appsAbuseListCmd(), appsAbuseShowCmd(), appsAbuseResolveCmd(), appsAbuseAckCmd()},
	}
}

func appsAbuseListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls"}, Short: "List abuse cases, newest first", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.String("status", "", "Only open, resolved, suspended or released")
			f.String("scope", "", "Only server or slice cases")
			f.String("slice", "", "Only the cases of this slice")
			f.String("workspace", "", "Only the cases of this workspace")
			f.String("type", "", "Only this slice abuse type")
		},
		Run: func(c *Ctx) error {
			status := strings.TrimSpace(c.String("status"))
			if status != "" && status != "open" && status != "resolved" && status != "suspended" && status != "released" {
				return usagef("--status must be open, resolved, suspended or released")
			}
			scope := strings.TrimSpace(c.String("scope"))
			if scope != "" && scope != "server" && scope != "slice" {
				return usagef("--scope must be server or slice")
			}
			typ := strings.TrimSpace(c.String("type"))
			if typ != "" && !sliceAbuseTypes[typ] {
				return usagef("--type must be one of mining, outbound_mail, network_scan, high_traffic, phishing, malware, copyright, legal or other")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{}
			for key, value := range map[string]string{"status": status, "scope": scope, "slice_id": strings.TrimSpace(c.String("slice")), "workspace": strings.TrimSpace(c.String("workspace")), "type": typ} {
				if value != "" {
					q.Set(key, value)
				}
			}
			d, err := cl.Get("/hostwolf/abuse-cases", q)
			if err != nil {
				return err
			}
			return printAbuseList(c, d)
		},
	}
}

func appsAbuseShowCmd() *Command {
	return &Command{
		Name: "show", Aliases: []string{"get"}, Short: "Show one abuse case", Args: "CASE", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/abuse-cases/"+pe(c.Arg(0)), nil)
			if err != nil {
				return err
			}
			return printAbuseCase(c, d, true)
		},
	}
}

func appsAbuseResolveCmd() *Command {
	return &Command{
		Name: "resolve", Short: "Resolve an open abuse case before its deadline", Args: "CASE", MinArgs: 1, MaxArgs: 1,
		Long: `The server stays running. --action is what you did (required, at most 2000 characters).
--tenant is an optional reference for your own records.`,
		Examples: []string{`hostwolf apps abuse resolve CASE --action "Disabled the tenant" --tenant tenant-9 --yes`},
		Flags: func(f *flagSet) {
			f.String("action", "", "What you did about the report")
			f.String("tenant", "", "Your reference for the tenant")
			yesFlags(f, "Resolve the abuse case")
		},
		Run: func(c *Ctx) error {
			action := strings.TrimSpace(c.String("action"))
			if action == "" {
				return usagef("--action is required")
			}
			if len([]rune(action)) > 2000 {
				return usagef("--action must be 2000 characters or fewer")
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not resolved. Run the same command with --yes to resolve the case. The server stays running."}
			}
			body := map[string]any{"action_taken": action}
			if tenant := strings.TrimSpace(c.String("tenant")); tenant != "" {
				body["tenant_ref"] = tenant
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/abuse-cases/"+pe(c.Arg(0))+"/resolve", body)
			if err != nil {
				return err
			}
			return printAbuseCase(c, d, false)
		},
	}
}

var sliceAbuseTypes = map[string]bool{"mining": true, "outbound_mail": true, "network_scan": true, "high_traffic": true, "phishing": true, "malware": true, "copyright": true, "legal": true, "other": true}

func appsAbuseAckCmd() *Command {
	return &Command{
		Name: "ack", Short: "Answer an abuse notice about a slice, once, before its deadline", Args: "CASE", MinArgs: 1, MaxArgs: 1,
		Long: `The slice keeps running. --action is what you did (required, at most 2000 characters) and
--tenant is your own reference of the end-user the notice is about (required, at most 200 characters).
A legal or confirmed report, and a repeat on the same slice or end-user soon after an earlier notice, cannot be answered:
the slice is stopped at the deadline.`,
		Examples: []string{`hostwolf apps abuse ack CASE --action "Disabled the scraper" --tenant user-9 --yes`},
		Flags: func(f *flagSet) {
			f.String("action", "", "What you did about the notice")
			f.String("tenant", "", "Your reference of the end-user")
			yesFlags(f, "Answer the abuse notice")
		},
		Run: func(c *Ctx) error {
			action := strings.TrimSpace(c.String("action"))
			tenant := strings.TrimSpace(c.String("tenant"))
			if action == "" {
				return usagef("--action is required")
			}
			if len([]rune(action)) > 2000 {
				return usagef("--action must be 2000 characters or fewer")
			}
			if tenant == "" {
				return usagef("--tenant is required")
			}
			if len([]rune(tenant)) > 200 {
				return usagef("--tenant must be 200 characters or fewer")
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not answered. Run the same command with --yes to answer the notice. The slice keeps running."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/abuse-cases/"+pe(c.Arg(0))+"/ack", map[string]any{"action_taken": action, "tenant_ref": tenant})
			if err != nil {
				return err
			}
			return printAbuseCase(c, d, false)
		},
	}
}

func printAbuseList(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	rows := list(field(d, "abuse_cases"))
	if len(rows) == 0 {
		c.Printf("No abuse cases.\n")
		return nil
	}
	for _, row := range rows {
		if err := printAbuseCase(c, row, false); err != nil {
			return err
		}
	}
	return nil
}

func printAbuseCase(c *Ctx, d any, full bool) error {
	if c.JSON {
		return printJSON(c, d)
	}
	if str(d, "scope") == "slice" {
		c.Printf("%s  %s  %s  %s\n", str(d, "id"), str(d, "status"), str(d, "slice_id"), str(d, "type"))
		if deadline := str(d, "deadline"); deadline != "" && str(d, "status") == "open" {
			c.Printf("  Answer before %s or the slice is stopped.\n", deadline)
		}
		if action := str(d, "action_taken"); action != "" {
			c.Printf("  Action %s\n", action)
		}
		if full {
			c.Printf("  Workspace %s\n  %s\n", str(d, "workspace"), str(d, "reason"))
		}
		return nil
	}
	c.Printf("%s  %s  %s\n", str(d, "id"), str(d, "status"), str(d, "source_ip"))
	c.Printf("  Server %s\n", firstNonEmpty(str(d, "server_uuid"), "(unknown)"))
	if deadline := str(d, "deadline"); deadline != "" && str(d, "status") == "open" {
		c.Printf("  Resolve before %s or the server is stopped.\n", deadline)
	}
	if action := str(d, "action_taken"); action != "" {
		c.Printf("  Action %s\n", action)
	}
	if full {
		if subject := str(d, "subject"); subject != "" {
			c.Printf("  %s\n", subject)
		}
		if body := str(d, "body"); body != "" {
			c.Printf("%s\n", body)
		}
	}
	return nil
}
