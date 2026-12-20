package main

import "strings"

// appsServerLogDrainsCmd: where an app server forwards its container logs (New Relic, Axiom or a custom Fluent Bit output). One destination
// can be on at a time; `off` stops the forwarding. Keys are never printed.
func appsServerLogDrainsCmd() *Command {
	appServerUUID := func(cl *Client, ref string) (string, any, error) {
		s, err := resolvePurchased(cl, ref)
		if err != nil {
			return "", nil, err
		}
		u := str(s, "server_uuid")
		if u == "" {
			return "", s, usagef("%s is not an app server (log drains are for app servers)", serverDisplayName(s))
		}
		return u, s, nil
	}
	state := func(d any) string {
		switch {
		case field(d, "is_logdrain_newrelic_enabled") == true:
			return "New Relic"
		case field(d, "is_logdrain_axiom_enabled") == true:
			return "Axiom"
		case field(d, "is_logdrain_custom_enabled") == true:
			return "custom Fluent Bit"
		}
		return "off"
	}
	patch := func(c *Ctx, ref string, body map[string]any) error {
		cl, err := c.apps()
		if err != nil {
			return err
		}
		u, s, err := appServerUUID(cl, ref)
		if err != nil {
			return err
		}
		r, err := cl.Do(Req{Method: "PATCH", Path: "/servers/" + pe(u) + "/log-drains", Body: body, Idempotent: true})
		if err != nil {
			return err
		}
		if c.JSON {
			return printJSON(c, r.Data)
		}
		c.Printf("Log drain of %s: %s.\n", serverDisplayName(s), state(r.Data))
		return nil
	}
	off := map[string]any{"is_logdrain_newrelic_enabled": false, "is_logdrain_axiom_enabled": false, "is_logdrain_custom_enabled": false}
	return &Command{
		Name: "log-drains", Aliases: []string{"log-drain"}, Short: "Forward an app server's container logs to New Relic, Axiom or a Fluent Bit output", Default: "show",
		Long: `One destination can be on at a time. 'off' stops the forwarding; 'set' turns the chosen destination on (turn the current one off first).
Keys and the Fluent Bit configuration are sent to the API and never printed.`,
		Examples: []string{
			"hostwolf apps servers log-drains show my-server",
			"hostwolf apps servers log-drains set my-server --axiom-key $KEY --axiom-dataset logs",
			"hostwolf apps servers log-drains set my-server --fluent-bit-file output.conf",
			"hostwolf apps servers log-drains off my-server",
		},
		Sub: []*Command{
			{Name: "show", Aliases: []string{"get"}, Short: "Show which destination is on", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					u, s, err := appServerUUID(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get("/servers/"+pe(u)+"/log-drains", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Log drain of %s: %s.\n", serverDisplayName(s), state(d))
					return nil
				}},
			{Name: "off", Short: "Stop forwarding logs", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error { return patch(c, c.Arg(0), off) }},
			{Name: "set", Short: "Turn one destination on", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) {
					f.String("new-relic-key", "", "New Relic license key")
					f.String("new-relic-endpoint", "", "New Relic Log API endpoint (EU or US)")
					f.String("axiom-key", "", "Axiom API key")
					f.String("axiom-dataset", "", "Axiom dataset name")
					f.String("fluent-bit-file", "", "File with the Fluent Bit output configuration")
					f.String("parser-file", "", "File with the Fluent Bit parser configuration (optional)")
				},
				Run: func(c *Ctx) error {
					nr, ax, fb := c.String("new-relic-key") != "" || c.String("new-relic-endpoint") != "", c.String("axiom-key") != "" || c.String("axiom-dataset") != "", c.String("fluent-bit-file") != ""
					n := 0
					for _, on := range []bool{nr, ax, fb} {
						if on {
							n++
						}
					}
					if n != 1 {
						return usagef("choose exactly one destination: --new-relic-key/--new-relic-endpoint, --axiom-key/--axiom-dataset or --fluent-bit-file")
					}
					body := map[string]any{}
					for k, v := range off {
						body[k] = v
					}
					switch {
					case nr:
						if c.String("new-relic-key") == "" || c.String("new-relic-endpoint") == "" {
							return usagef("New Relic needs --new-relic-key and --new-relic-endpoint")
						}
						body["logdrain_newrelic_license_key"], body["logdrain_newrelic_base_uri"], body["is_logdrain_newrelic_enabled"] = c.String("new-relic-key"), c.String("new-relic-endpoint"), true
					case ax:
						if c.String("axiom-key") == "" || c.String("axiom-dataset") == "" {
							return usagef("Axiom needs --axiom-key and --axiom-dataset")
						}
						body["logdrain_axiom_api_key"], body["logdrain_axiom_dataset_name"], body["is_logdrain_axiom_enabled"] = c.String("axiom-key"), c.String("axiom-dataset"), true
					default:
						b, err := readFile(c.String("fluent-bit-file"))
						if err != nil {
							return usagef("could not read %s", c.String("fluent-bit-file"))
						}
						body["logdrain_custom_config"], body["is_logdrain_custom_enabled"] = strings.TrimSpace(string(b)), true
						if p := c.String("parser-file"); p != "" {
							pb, err := readFile(p)
							if err != nil {
								return usagef("could not read %s", p)
							}
							body["logdrain_custom_config_parser"] = strings.TrimSpace(string(pb))
						}
					}
					return patch(c, c.Arg(0), body)
				}},
		},
	}
}
