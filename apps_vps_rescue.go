package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ---- VPS details, rescue mode and the browser console ---------------------------------

func appsVPSListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls"}, Short: "List your VPS with city, status and rescue mode", MaxArgs: 0,
		Examples: []string{"hostwolf apps vps list", "hostwolf apps vps list --label env=prod --label role=web"},
		Flags: func(f *flagSet) {
			f.Var(new(repeatable), "label", "Only VPS with this label, key=value (repeat to require every label)")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			pairs := repeated(c, "label")
			if _, err := parseLabels(pairs); err != nil {
				return err
			}
			var query url.Values
			if len(pairs) > 0 {
				query = url.Values{}
				for _, pair := range pairs {
					query.Add("label", pair)
				}
			}
			d, err := cl.Get("/hostwolf/servers", query)
			if err != nil {
				return err
			}
			var vps []any
			for _, s := range list(d) {
				if str(s, "kind") == "vps" {
					vps = append(vps, s)
				}
			}
			if c.JSON {
				if vps == nil {
					vps = []any{}
				}
				return printJSON(c, vps)
			}
			showLabels := len(pairs) > 0
			for _, s := range vps {
				if labelsText(s) != "" {
					showLabels = true
				}
			}
			var rows [][]string
			for _, s := range vps {
				row := []string{str(s, "uuid"), str(s, "name"), strings.ToUpper(str(s, "size")), cityText(s), str(s, "ip"),
					vpsStatusText(s), rescueText(s), money(s, "monthly_price") + "/mo"}
				if showLabels {
					row = append(row, firstNonEmpty(labelsText(s), "-"))
				}
				rows = append(rows, row)
			}
			headers := []string{"UUID", "NAME", "SIZE", "CITY", "IP", "STATUS", "RESCUE", "PRICE"}
			if showLabels {
				headers = append(headers, "LABELS")
			}
			table(c, headers, rows)
			return nil
		},
	}
}

func appsVPSGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show", "status"}, Short: "Show one VPS, its rescue mode and its browser console link", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps vps get my-vps", "hostwolf apps vps get my-vps --json"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, v)
			}
			kv(c, "UUID", str(v, "uuid"), "Name", str(v, "name"), "Size", strings.ToUpper(str(v, "size")),
				"City", cityText(v), "City key", cityKey(v), "Status", str(v, "status"), "Rescue mode", rescueText(v),
				"Power state", powerText(v), "Last action", str(v, "action_error"),
				"Hostname", str(v, "hostname"), "IP", str(v, "ip"), "IPv6", str(v, "ipv6"),
				"Private IP", str(v, "private_ip"), "Private hostname", str(v, "private_hostname"), "OS", str(v, "os"),
				"Labels", labelsText(v), "Placement group", str(v, "placement_group"), "Boot", str(v, "boot"), "Agent", agentMode(v), "Firewall", firewallSummary(v),
				"Web console", consoleTypeText(v), "Console page", str(v, "console_url"),
				"Price", money(v, "monthly_price")+" a month", "Cancels at period end", yesOnly(boolean(v, "cancel_at_period_end")), "Created", str(v, "created_at"))
			return nil
		},
	}
}

func appsVPSRescueCmd() *Command {
	return &Command{
		Name: "rescue", Short: "Start or leave rescue mode (a separate rescue system to repair the VPS)",
		Long: `Rescue mode restarts the VPS into a separate rescue system so you can repair it,
for example after a broken boot or a lost SSH key. The VPS's own disk is kept;
the rescue system shows it and the command to mount it. Sign in as root over
SSH with the VPS's SSH key (keys on the VPS's own disk work too), or open the
web console ('hostwolf apps vps console'), which needs no sign-in in rescue
mode. There is no root password.

While rescue mode is on, rebuild, resize, restores and every power action,
reboot included, are refused. Leave rescue mode to boot the VPS's own disk
again. Only team owners and admins can switch rescue mode.`,
		Sub: []*Command{rescueSwitchCmd(true), rescueSwitchCmd(false)},
	}
}

func rescueSwitchCmd(on bool) *Command {
	cmd := &Command{
		Name: "on", Aliases: []string{"start", "enable"}, Short: "Restart the VPS into the rescue system (asks first; --yes to skip)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps vps rescue on my-vps", "hostwolf apps vps rescue on my-vps --yes --json"},
	}
	if !on {
		cmd.Name, cmd.Aliases, cmd.Short = "off", []string{"stop", "leave", "disable"}, "Leave rescue mode and boot the VPS's own disk again (asks first; --yes to skip)"
		cmd.Examples = []string{"hostwolf apps vps rescue off my-vps", "hostwolf apps vps rescue off my-vps --yes"}
	}
	cmd.Flags = func(f *flagSet) {
		f.Bool("yes", false, "Do not ask; go ahead")
		f.Bool("confirm", false, "Same as --yes")
		f.String("idempotency-key", "", "Reuse a key when retrying so the VPS is never switched twice")
	}
	cmd.Run = func(c *Ctx) error {
		cl, err := c.apps()
		if err != nil {
			return err
		}
		v, err := resolveVPS(cl, c.Arg(0))
		if err != nil {
			return err
		}
		state := firstNonEmpty(str(v, "rescue"), "off")
		if on && state != "off" {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s is already in rescue mode (%s). Leave it with: hostwolf apps vps rescue off %s", vpsLabel(v), state, str(v, "uuid"))}
		}
		if !on && state == "off" {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s is not in rescue mode.", vpsLabel(v))}
		}
		what := "restart VPS " + vpsLabel(v) + " into the rescue system. Everything running on it stops until you leave rescue mode"
		if !on {
			what = "leave rescue mode and restart VPS " + vpsLabel(v) + " from its own disk. Anything not saved to the VPS's disk in the rescue system is lost"
		}
		if err := askYes(c, what); err != nil {
			return err
		}
		key := firstNonEmpty(c.String("idempotency-key"), newUUID())
		r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/vps/" + pe(str(v, "uuid")) + "/rescue", Body: map[string]any{"enabled": on},
			Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
		if err != nil {
			return rescueError(err, v)
		}
		if c.JSON {
			// Rescue mode signs in with SSH keys; an older answer's one-time password is never printed.
			if m, ok := r.Data.(map[string]any); ok {
				delete(m, "root_password")
			}
			return printJSON(c, r.Data)
		}
		id := str(v, "uuid")
		if !on {
			c.Printf("Leaving rescue mode on %s. The VPS restarts from its own disk.\n", vpsLabel(v))
			c.Printf("Watch the status (rescue: stopping, then off) with: hostwolf apps vps get %s\n", id)
			return nil
		}
		target := "root@" + firstNonEmpty(str(v, "ip"), str(v, "hostname"), "<ip>")
		c.Printf("Rescue mode is starting on %s. In a minute or two, sign in with SSH as %s using your SSH key, or open the web console: %s\n",
			vpsLabel(v), target, consoleLink(cl, v))
		c.Printf("In the rescue system the web console needs no sign-in, and the welcome text shows the VPS's disk and how to mount it.\n")
		c.Printf("Power actions, reboot included, are refused until you leave rescue mode.\n")
		c.Printf("Watch the status (rescue: starting, then on) with: hostwolf apps vps get %s\n", id)
		c.Printf("When you are done: hostwolf apps vps rescue off %s\n", id)
		return nil
	}
	return cmd
}

func appsVPSConsoleCmd() *Command {
	return &Command{
		Name: "console", Short: "Print the link to the VPS's browser console (--open opens it)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Long: `The web console is a terminal in your browser, on the VPS's page in the
Hostwolf console (our own site). Sign in with the VPS's SSH key or password; in
rescue mode no sign-in is needed. It only works in the browser, not over the
API, so this command prints the link.`,
		Examples: []string{"hostwolf apps vps console my-vps", "hostwolf apps vps console my-vps --open"},
		Flags:    func(f *flagSet) { f.Bool("open", false, "Open the link in your browser") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			link := consoleLink(cl, v)
			if c.JSON {
				return printJSON(c, map[string]any{"uuid": str(v, "uuid"), "name": str(v, "name"), "console_url": link,
					"console_type": field(v, "console_type"), "rescue": firstNonEmpty(str(v, "rescue"), "off")})
			}
			c.Info("Web console of %s: a terminal in your browser, on the VPS page:", vpsLabel(v))
			openOrPrint(c, link)
			return nil
		},
	}
}

// askYes asks "Type yes" on a terminal; without one (or with --json) it needs --yes.
func askYes(c *Ctx, what string) error {
	if c.Bool("yes") || c.Bool("confirm") {
		return nil
	}
	msg := fmt.Sprintf("Not done: this would %s.\nRun the same command again with --yes to go ahead.", what)
	if c.JSON || !c.Env.StdinIsTerminal || c.Env.Stdin == nil {
		if c.JSON {
			if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true}); err != nil {
				return err
			}
		}
		return &ExitError{Code: exitConfirm, Msg: msg}
	}
	fmt.Fprintf(c.Env.Stderr, "This will %s.\nType yes to go ahead: ", what)
	line, _ := bufio.NewReader(c.Env.Stdin).ReadString('\n')
	if strings.ToLower(strings.TrimSpace(line)) != "yes" {
		return &ExitError{Code: exitConfirm, Msg: "Not done."}
	}
	return nil
}

func rescueText(v any) string {
	if str(v, "kind") != "vps" && str(v, "rescue") == "" {
		return ""
	}
	return firstNonEmpty(str(v, "rescue"), "off")
}

// powerText is the power state the service last verified a VPS in ("on" or "off"): "" for anything else, and for a
// VPS it has not read yet.
func powerText(v any) string {
	p := str(v, "power")
	if str(v, "kind") != "vps" || (p != "on" && p != "off") {
		return ""
	}
	return p
}

// vpsStatusText is the status of a VPS, with "powered off" after it: a switched-off VPS answers "ready", because the
// power actions and the web console still work.
func vpsStatusText(v any) string {
	status := str(v, "status")
	if powerText(v) == "off" {
		status += " (powered off)"
	}
	return status
}

// consoleTypeText is the same on every VPS: the web console is a terminal in the browser.
func consoleTypeText(v any) string {
	if str(v, "kind") != "vps" && str(v, "console_type") == "" {
		return ""
	}
	return "terminal in the browser"
}

// consoleLink is the VPS page in the console, where the web console opens.
func consoleLink(cl *Client, v any) string {
	return firstNonEmpty(str(v, "console_url"), strings.TrimRight(cl.Base, "/")+"/hostwolf/vps/"+pe(str(v, "uuid")))
}

// rescueError turns the rescue API errors into a next step.
func rescueError(err error, v any) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	id := str(v, "uuid")
	switch apiCode(ae) {
	case "rescue_active":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s is already in rescue mode. Leave it with: hostwolf apps vps rescue off %s", firstNonEmpty(ae.Message, "rescue mode is on"), vpsLabel(v), id)}
	case "rescue_inactive":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s is not in rescue mode.", firstNonEmpty(ae.Message, "rescue mode is off"), vpsLabel(v))}
	case "rescue_unavailable":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nRescue mode is not available for this VPS right now. Try again later or open the browser console: hostwolf apps vps console %s", firstNonEmpty(ae.Message, "rescue mode is unavailable"), id)}
	}
	if ae.Status == 403 {
		return &ExitError{Code: exitError, Msg: "Error: " + firstNonEmpty(ae.Message, "Only team owners and admins can switch rescue mode.")}
	}
	return vpsError(err, v)
}
