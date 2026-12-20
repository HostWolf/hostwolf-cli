package main

import (
	"strings"
)

func appsLimitsCmd() *Command {
	return &Command{
		Name: "limits", Short: "Your limit tier, what you use, and a form to ask for more", Default: "show",
		Long: `Your limits grow by themselves when you meet the rules of the next tier; they are never
lowered below what you run, and prices do not change. "apps limits request" sends a request to a person.
The trusted and free classes and internet egress are only ever granted that way.`,
		Sub: []*Command{appsLimitsShowCmd(), appsLimitsRequestCmd(), appsLimitsRequestShowCmd()},
	}
}

func appsLimitsShowCmd() *Command {
	return &Command{
		Name: "show", Aliases: []string{"get"}, Short: "Tier, every limit with used and max, rules for the next tier", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/limits", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Tier %s (%s)", str(d, "tier"), str(d, "tier_name"))
			if boolean(d, "frozen") {
				c.Printf("  on hold")
			}
			c.Printf("\n")
			for _, name := range []string{"slices", "workspaces", "volumes", "inflight", "spend_cap_day", "servers", "fleet_servers"} {
				used := str(d, "limits."+name+".used")
				if used == "" {
					used = "-"
				}
				c.Printf("  %-14s %s / %s\n", name, used, firstNonEmpty(str(d, "limits."+name+".max"), "-"))
			}
			if next := field(d, "next_tier"); next != nil {
				c.Printf("Next: tier %s (%s)\n", str(next, "tier"), str(next, "name"))
				for _, need := range list(field(next, "needs")) {
					mark := "not yet"
					if boolean(need, "met") {
						mark = "met"
					}
					c.Printf("  %-34s %s\n", str(need, "rule")+" "+str(need, "value"), mark)
				}
			}
			return nil
		},
	}
}

func appsLimitsRequestCmd() *Command {
	return &Command{
		Name: "request", Short: "Ask for a higher limit", MaxArgs: 0,
		Long: `--limit is slices, workspaces, volumes, inflight, spend_cap_day, classes or egress.
--to is the number you want, or trusted / free (classes) or internet (egress). At most 3 requests a day.`,
		Examples: []string{`hostwolf apps limits request --limit slices --to 100 --reason "CI fan-out" --yes`},
		Flags: func(f *flagSet) {
			f.String("limit", "", "Which limit")
			f.String("to", "", "The number you want, or trusted, free or internet")
			f.String("reason", "", "Why you need it (at most 1000 characters)")
			f.String("use-case", "", "What you run (at most 500 characters)")
			yesFlags(f, "Send the request")
		},
		Run: func(c *Ctx) error {
			limit, to, reason := strings.TrimSpace(c.String("limit")), strings.TrimSpace(c.String("to")), strings.TrimSpace(c.String("reason"))
			if limit == "" || to == "" || reason == "" {
				return usagef("--limit, --to and --reason are required")
			}
			if len([]rune(reason)) > 1000 {
				return usagef("--reason must be 1000 characters or fewer")
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not sent. Run the same command with --yes to send the request."}
			}
			body := map[string]any{"limit": limit, "requested": to, "reason": reason}
			if useCase := strings.TrimSpace(c.String("use-case")); useCase != "" {
				body["use_case"] = useCase
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/limits/requests", body)
			if err != nil {
				return err
			}
			return printLimitRequest(c, d)
		},
	}
}

func appsLimitsRequestShowCmd() *Command {
	return &Command{
		Name: "request-show", Short: "Show a limit request", Args: "REQUEST", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/limits/requests/"+pe(c.Arg(0)), nil)
			if err != nil {
				return err
			}
			return printLimitRequest(c, d)
		},
	}
}

func printLimitRequest(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("%s  %s  %s -> %s\n", str(d, "id"), str(d, "status"), str(d, "limit"), str(d, "requested"))
	if note := str(d, "note"); note != "" {
		c.Printf("  %s\n", note)
	}
	return nil
}
