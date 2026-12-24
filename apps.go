package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var pe = url.PathEscape

func appsCmd() *Command {
	return &Command{
		Name: "apps", Aliases: []string{"app"}, Short: "Hostwolf Apps: app servers, VPS, apps, workers, jobs, databases, volumes and spend",
		Long: `Talks to the Hostwolf Apps API (console.hostwolf.net) with your Apps API token.
Apps, servers and databases can be named by uuid or by name.
'hostwolf apps vps create' orders a VPS (from account credit, or with a payment page).
'hostwolf apps servers purchase' orders an app, database or storage server.
'hostwolf apps servers create' only prints a checkout link and never buys.`,
		Sub: []*Command{
			appsServersCmd(), appsVPSCmd(), appsSSHKeysCmd(), appsStorageCmd(), appsSlicesCmd(), appsPrivateNetworkCmd(),
			appsResourceReadCmd("metrics", false), appsResourceReadCmd("storages", false),
			appsCreateCmd(), appsListCmd(), appsGetCmd(), appsRunCmd(), appsDeployCmd(), appsLogsCmd(), appsUsageCmd(), appsRestartCmd(), appsStopCmd(), appsStartCmd(),
			appsRollbackCmd(), appsDeploymentsCmd(), appsEnvCmd(),
			appsDomainsCmd(), appsAutoscalingCmd(), appsWorkersCmd(), appsJobsCmd(),
			appsCopiesCmd(), appsDatabasesCmd(), appsVolumesCmd(), appsSpendCmd(), appsBillingCmd(), appsNotificationsCmd(), appsWebhooksCmd(), appsAbuseCmd(), appsLimitsCmd(), appsAlertsCmd(), appsAuditCmd(), appsTeamCmd(), appsWhoamiCmd(),
		},
	}
}

func (c *Ctx) apps() (*Client, error) { return c.client(productApps) }

// ---- resolving names --------------------------------------------------------------

func isNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == 404 || ae.Status == 422)
}

// pick finds the one item whose uuid or any of the name fields equals ref.
func pick(items []any, ref, what string, fields ...string) (any, error) {
	var hits []any
	for _, it := range items {
		if str(it, "uuid") == ref {
			return it, nil
		}
	}
	for _, it := range items {
		for _, f := range fields {
			if v := str(it, f); v != "" && strings.EqualFold(v, ref) {
				hits = append(hits, it)
				break
			}
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return nil, &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: no %s called %q.", what, ref)}
	}
	return nil, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %d %ss are called %q; use the uuid.", len(hits), what, ref)}
}

func resolveApp(cl *Client, ref string) (any, error) {
	if looksLikeID(ref) {
		d, err := cl.Get("/applications/"+pe(ref), nil)
		if err == nil {
			return d, nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}
	all, err := cl.Get("/applications", nil)
	if err != nil {
		return nil, err
	}
	return pick(list(all), ref, "app", "name")
}

// pageSize is how many rows getAllPages asks for per call; the API caps a page at 200.
const pageSize = 100

// getAllPages reads a list the API pages with per_page/page (a plain array or {data: [...]}),
// page after page until one comes back short, so a long list is never cut at the API's cap.
func getAllPages(cl *Client, path string, q url.Values) ([]any, error) {
	var out []any
	for page := 1; ; page++ {
		pq := url.Values{}
		for k, v := range q {
			pq[k] = v
		}
		pq.Set("per_page", strconv.Itoa(pageSize))
		pq.Set("page", strconv.Itoa(page))
		d, err := cl.Get(path, pq)
		if err != nil {
			return nil, err
		}
		rows := list(d)
		out = append(out, rows...)
		if len(rows) < pageSize {
			return out, nil
		}
	}
}

// pageQuery turns --per-page/--page into query values (nil when neither was given); it reports
// whether the caller asked for one specific page.
func pageQuery(c *Ctx) (url.Values, bool, error) {
	q := url.Values{}
	if c.IsSet("per-page") {
		n := c.Int("per-page")
		if n < 1 || n > 200 {
			return nil, false, usagef("--per-page must be from 1 to 200")
		}
		q.Set("per_page", strconv.Itoa(n))
	}
	if c.IsSet("page") {
		n := c.Int("page")
		if n < 1 {
			return nil, false, usagef("--page must be 1 or more")
		}
		q.Set("page", strconv.Itoa(n))
	}
	return q, len(q) > 0, nil
}

func resolvePurchased(cl *Client, ref string) (any, error) {
	if looksLikeID(ref) {
		d, err := cl.Get("/hostwolf/servers/"+pe(ref), nil)
		if err == nil {
			return d, nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}
	all, err := getAllPages(cl, "/hostwolf/servers", nil)
	if err != nil {
		return nil, err
	}
	return pick(all, ref, "server", "name", "hostname", "server_uuid")
}

func resolveDB(cl *Client, ref string) (any, error) {
	// Database ids are canonical UUIDs; a name never goes to the uuid lookup.
	if uuidRe.MatchString(ref) {
		d, err := cl.Get("/managed-databases/"+pe(ref), nil)
		if err == nil {
			return d, nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}
	all, err := cl.Get("/managed-databases", nil)
	if err != nil {
		return nil, err
	}
	return pick(list(all), ref, "database", "name", "hostname")
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func looksLikeID(s string) bool { return idRe.MatchString(s) }

// ---- servers ----------------------------------------------------------------------

func appsServersCmd() *Command {
	return &Command{
		Name: "servers", Aliases: []string{"server"}, Short: "App servers, database servers and VPS you rent", Default: "list",
		Sub: []*Command{
			appsServerLabelsCmd(false), appsServerProtectCmd(false), appsServerLogDrainsCmd(), appsResourceReadCmd("metrics", true),
			appsServerPowerCmd("restart"), appsServerPowerCmd("stop"), appsServerPowerCmd("start"),
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List your servers with size, city, status and price", MaxArgs: 0,
				Flags: func(f *flagSet) {
					f.Int("per-page", 0, "Servers per page (1-200); without --per-page and --page every server is listed")
					f.Int("page", 1, "Page number, with --per-page")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					pq, paged, err := pageQuery(c)
					if err != nil {
						return err
					}
					var d any
					if paged {
						d, err = cl.Get("/hostwolf/servers", pq)
					} else {
						d, err = getAllPages(cl, "/hostwolf/servers", nil)
					}
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, s := range list(d) {
						name := serverDisplayName(s)
						if boolean(s, "autoscaled") {
							name += " (autoscaled)"
						}
						status := vpsStatusText(s)
						if status == "deleted" || status == "deleting" {
							name += " (deleted)"
						}
						if r := rescueText(s); r != "" && r != "off" {
							status += " (rescue " + r + ")"
						}
						if str(s, "suspended_for_balance_at") != "" {
							status += " (credit ran out)"
						}
						rows = append(rows, []string{str(s, "uuid"), name, serverKindText(s), strings.ToUpper(str(s, "size")), hardwareShort(field(s, "hardware")), cityText(s), status, money(s, "monthly_price") + "/mo"})
					}
					table(c, []string{"UUID", "NAME", "KIND", "SIZE", "HARDWARE", "CITY", "STATUS", "PRICE"}, rows)
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one server", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolvePurchased(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, s)
					}
					kv(c, "UUID", str(s, "uuid"), "Name", serverDisplayName(s), "Kind", serverKindText(s), "Size", strings.ToUpper(str(s, "size")), "Hardware", hardwareText(field(s, "hardware")),
						"City", cityText(s), "City key", cityKey(s), "Status", str(s, "status"), "Rescue mode", rescueText(s),
						"Power state", powerText(s), "Last action", str(s, "action_error"),
						"Hostname", str(s, "hostname"), "IP", str(s, "ip"), "IPv6", str(s, "ipv6"),
						"Stopped, credit ran out", dateText(str(s, "suspended_for_balance_at")),
						"Private IP", str(s, "private_ip"), "Private hostname", str(s, "private_hostname"), "OS", str(s, "os"),
						"Web console", consoleTypeText(s), "Console page", str(s, "console_url"), "Price", money(s, "monthly_price")+" a month",
						"App server uuid", str(s, "server_uuid"), "Cancels at period end", yesOnly(boolean(s, "cancel_at_period_end")), "Created", str(s, "created_at"))
					return nil
				},
			},
			{
				Name: "incidents", Short: "Incidents: what is wrong with which product in which city, and whether new orders there are paused", Args: "[incident-id]", MaxArgs: 1,
				Flags: func(f *flagSet) {
					f.String("status", "", "open or resolved (default: both; resolved ones of the last 30 days)")
					f.String("product", "", "servers, vps, databases, storage or slices")
					f.String("lang", "", "language of the sentences: en, de, fr, es or fi (default: your account language)")
				},
				Run: func(c *Ctx) error {
					if s := c.String("status"); s != "" && s != "open" && s != "resolved" {
						return usagef("--status must be open or resolved")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					w := func(key string) string { return incidentWord(c.String("lang"), key) }
					q := url.Values{}
					for _, k := range []string{"status", "product", "lang"} {
						if v := c.String(k); v != "" {
							q.Set(k, v)
						}
					}
					if len(c.Args) == 1 {
						d, err := cl.Get("/hostwolf/incidents/"+url.PathEscape(c.Arg(0)), url.Values{"lang": q["lang"]})
						if err != nil {
							return err
						}
						if c.JSON {
							return printJSON(c, d)
						}
						c.Printf("%s\n%s %s %s", str(d, "title"), str(d, "status_label"), w("since"), str(d, "started_at"))
						if r := str(d, "resolved_at"); r != "" {
							c.Printf(", %s %s", w("resolved"), r)
						}
						c.Println()
						if boolean(d, "orders_paused") {
							c.Println(w("paused"))
						}
						if v := field(d, "affects_your_team"); v != nil {
							if boolean(d, "affects_your_team") {
								c.Println(w("mine"))
							} else {
								c.Println(w("notmine"))
							}
						}
						c.Println()
						for _, u := range list(field(d, "updates")) {
							c.Printf("%s  %s  %s\n", str(u, "at"), str(u, "status_label"), str(u, "text"))
							if n := str(u, "note"); n != "" {
								c.Printf("    %s\n", n)
							}
						}
						return nil
					}
					d, err := cl.Get("/hostwolf/incidents", q)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, i := range list(field(d, "incidents")) {
						paused := w("no")
						if boolean(i, "orders_paused") {
							paused = w("yes")
						}
						rows = append(rows, []string{str(i, "id"), str(i, "title"), str(i, "status_label"), paused, str(i, "started_at")})
					}
					if len(rows) == 0 {
						c.Println(w("none"))
						return nil
					}
					table(c, []string{"ID", w("h_incident"), w("h_status"), w("h_paused"), w("h_started")}, rows)
					return nil
				},
			},
			{
				Name: "regions", Aliases: []string{"cities"}, Short: "Cities servers are sold in, cheapest first, with the monthly price", MaxArgs: 0,
				Flags: func(f *flagSet) {
					f.String("size", "s", "Server size: s, m, l, xl (shared CPU) or ds, dm, dl, dxl (dedicated CPU); 4/8/16/32 GB RAM")
					f.String("kind", "app", "app (app, database and storage servers) or vps: a plain VPS can run on a different machine in the same city")
				},
				Run: func(c *Ctx) error {
					kind := c.String("kind")
					if kind != "app" && kind != "vps" {
						return usagef("--kind must be app or vps")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/hostwolf/regions", url.Values{"size": {c.String("size")}, "kind": {kind}})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, r := range list(field(d, "regions")) {
						avail := "yes"
						if !boolean(r, "available") {
							avail = "sold out"
						}
						// Dynamic pricing: a city whose price is not available right now has no number (monthly_price is null) and says so.
						price := "-"
						if p := money(r, "monthly_price"); p != "" {
							price = p + "/mo"
						}
						if str(r, "unavailable_sizes."+str(d, "size")+".code") == "price_unavailable" {
							avail = "price unavailable"
						}
						// A city can be listed as available while this size cannot be bought there right now: orderable.<size> says so (C-6).
						if o, ok := field(r, "orderable."+str(d, "size")).(bool); ok && !o && avail == "yes" {
							avail = "sold out"
						}
						row := []string{str(r, "city"), cityKeyOf(str(r, "id"), str(r, "city")), str(r, "country"), hardwareShort(field(r, "hardware")), price, avail}
						if kind == "vps" {
							row = append(row, groupsText(r))
						}
						rows = append(rows, row)
					}
					c.Printf("Size %s. The hardware is what you get in each city (CPU, RAM and disk in GiB, as the operating system shows them); it differs from city to city.\n\n", strings.ToUpper(str(d, "size")))
					headers := []string{"CITY", "KEY", "COUNTRY", "HARDWARE", "PRICE", "AVAILABLE"}
					if kind == "vps" {
						headers = append(headers, "GROUPS")
					}
					table(c, headers, rows)
					if oses := list(field(d, "operating_systems")); len(oses) > 0 {
						c.Println()
						c.Println("Operating systems:")
						var orows [][]string
						for _, o := range oses {
							orows = append(orows, []string{str(o, "id"), str(o, "name")})
						}
						table(c, []string{"ID", "NAME"}, orows)
					}
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"buy", "order"}, Short: "Price a new server and print its checkout link (the CLI never buys)", MaxArgs: 0,
				Long: `Shows the monthly price of the size in the city, then prints the console link that
opens the order form already filled in. You review it and pay there; the CLI
never places an order. To order an app, database or storage server from here,
use 'hostwolf apps servers purchase'.`,
				Examples: []string{"hostwolf apps servers create --size m --city frankfurt", "hostwolf apps servers create --kind vps --size s --city nuremberg --open"},
				Flags: func(f *flagSet) {
					f.String("kind", "app", "app (app server), vps or database (database server)")
					f.String("size", "s", "Size: s, m, l, xl (shared) or ds, dm, dl, dxl (dedicated); 4/8/16/32 GB RAM")
					f.String("city", "", "City name or city key, e.g. nuremberg (default: the cheapest available)")
					f.String("region", "", "Same as --city")
					f.Bool("open", false, "Open the link in your browser")
				},
				Run: func(c *Ctx) error {
					kind := c.String("kind")
					if kind != "app" && kind != "vps" && kind != "database" {
						return usagef("--kind must be app, vps or database")
					}
					size := strings.ToLower(c.String("size"))
					if !validSize(size) {
						return usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					q := url.Values{"size": {size}}
					if kind == "vps" {
						q.Set("kind", "vps")
					}
					d, err := cl.Get("/hostwolf/regions", q)
					if err != nil {
						return err
					}
					city := firstNonEmpty(c.String("city"), c.String("region"))
					region, err := pickRegion(list(field(d, "regions")), city)
					if err != nil {
						return err
					}
					key := firstNonEmpty(cityKeyOf(str(region, "id"), str(region, "city")), str(region, "id"))
					link := cl.Base + "/hostwolf/servers?" + url.Values{"kind": {kind}, "size": {size}, "region": {key}}.Encode()
					if c.JSON {
						return printJSON(c, map[string]any{"kind": kind, "size": size, "region": key, "city": str(region, "city"),
							"hardware": field(region, "hardware"), "monthly_price": field(region, "monthly_price"), "currency": "USD", "checkout_url": link, "purchased": false})
					}
					label := map[string]string{"app": "App server", "vps": "VPS", "database": "Database server"}[kind]
					if specs := hardwareText(field(region, "hardware")); specs != "" {
						specs = " (" + specs + ")"
						c.Printf("%s, size %s%s in %s: %s a month.\n", label, strings.ToUpper(size), specs, str(region, "city"), money(region, "monthly_price"))
					} else {
						c.Printf("%s, size %s in %s: %s a month.\n", label, strings.ToUpper(size), str(region, "city"), money(region, "monthly_price"))
					}
					c.Printf("Nothing was bought. Finish the order and pay in the console:\n")
					openOrPrint(c, link)
					return nil
				},
			},
			appsServerPurchaseCmd(),
			appsServerCheckoutCmd(),
			appsServerUpdateCmd(),
			{
				Name: "upgrade", Aliases: []string{"resize"}, Short: "Change a server's size, larger or smaller (shows the new price; --confirm to go ahead)",
				Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Long: `Without --confirm, prints the new monthly price, the difference, how the change
will run (apps stay online, or a short restart), the expected downtime and a
note about the disk. With --confirm, starts the change; the new price is billed
from when it finishes (prorated on the next invoice).

--mode picks how an app server changes size:
  auto       (default) apps stay online when possible, otherwise a short restart
  replace    apps always stay online; refused when that is not possible
  in_place   the server restarts briefly

A change that restarts the server needs your acknowledgement. On a terminal the
command asks; in scripts pass --acknowledge-restart (or --mode in_place).
App servers can also be made smaller, if the used disk fits the smaller size.`,
				Examples: []string{"hostwolf apps servers upgrade my-server --size m", "hostwolf apps servers upgrade my-server --size m --confirm",
					"hostwolf apps servers upgrade my-server --size l --mode replace --confirm",
					"hostwolf apps servers upgrade my-vps --size l --confirm --acknowledge-restart"},
				Flags: func(f *flagSet) {
					f.String("size", "", "New size: s, m, l, xl or ds, dm, dl, dxl (same CPU type as the server)")
					f.String("mode", "", "App servers: auto (default), replace (no restart) or in_place (short restart)")
					f.Bool("acknowledge-restart", false, "Accept the short restart the quote announces (needed with --confirm when not on a terminal)")
					confirmFlag(f, "Start the change at the quoted price")
					f.String("idempotency-key", "", "Reuse a key when retrying so one change never runs twice")
				},
				Run: func(c *Ctx) error {
					size := strings.ToLower(c.String("size"))
					if !validSize(size) {
						return usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
					}
					mode := strings.ToLower(c.String("mode"))
					if mode != "" && mode != "auto" && mode != "replace" && mode != "in_place" {
						return usagef("--mode must be auto, replace or in_place")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolvePurchased(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if str(s, "kind") == "vps" && mode != "" && mode != "auto" {
						return usagef("--mode is for app servers. A VPS restarts briefly when its size changes: add --acknowledge-restart to accept that")
					}
					path := "/servers/" + pe(str(s, "uuid")) + "/resize"
					quoteBody := map[string]any{"size": size}
					if mode != "" {
						quoteBody["resize_mode"] = mode
					}
					quote, err := cl.Send("POST", path, quoteBody)
					if err != nil {
						return resizeError(err, str(s, "kind"))
					}
					restarts := resizeRestarts(quote, mode)
					if !c.Bool("confirm") {
						if c.JSON {
							if err := printJSON(c, quote); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: "Nothing was changed. Run the same command with --confirm to go ahead."}
						}
						c.Printf("Resize %s from %s to %s:\n", str(s, "name"), strings.ToUpper(str(quote, "from_size")), strings.ToUpper(str(quote, "to_size")))
						kv(c, "  New hardware", hardwareText(field(quote, "hardware")), "  New price", money(quote, "monthly_price_new")+" a month", "  Now", money(quote, "monthly_price_old")+" a month",
							"  Difference", signedMoney(quote, "monthly_price_difference")+" a month", "  How", resizeHow(quote, restarts), "  Downtime", str(quote, "downtime_estimate"), "  Disk", str(quote, "disk_note"))
						if restarts {
							c.Printf("This restarts the server briefly. Add --acknowledge-restart (or --mode in_place) to accept that, or --mode replace to keep your apps online.\n")
						}
						return &ExitError{Code: exitConfirm, Msg: "Not done. Run the same command with --confirm to resize at this price."}
					}
					ack := c.Bool("acknowledge-restart") || mode == "in_place"
					if restarts && !ack {
						if c.JSON || !c.Env.StdinIsTerminal || c.Env.Stdin == nil {
							return &ExitError{Code: exitConfirm, Msg: "Not done: this resize restarts the server briefly (" + firstNonEmpty(str(quote, "downtime_estimate"), "apps without another copy are offline meanwhile") + ").\nRun the same command again with --acknowledge-restart (or --mode in_place) to accept the restart, or --mode replace to keep your apps online."}
						}
						fmt.Fprintf(c.Env.Stderr, "This resize restarts the server briefly: %s\nType yes to accept the restart: ", firstNonEmpty(str(quote, "downtime_estimate"), "apps without another copy are offline meanwhile"))
						line, _ := bufio.NewReader(c.Env.Stdin).ReadString('\n')
						if strings.ToLower(strings.TrimSpace(line)) != "yes" {
							return &ExitError{Code: exitConfirm, Msg: "Not done."}
						}
						ack = true
					}
					body := confirmBody(size, quote)
					if mode != "" {
						body["resize_mode"] = mode
					}
					if ack {
						body["acknowledge_restart"] = true
					}
					if v, ok := field(quote, "monthly_price_new").(json.Number); ok {
						body["expected_monthly_price"] = v
					}
					key := firstNonEmpty(c.String("idempotency-key"), newUUID())
					r, err := cl.Do(Req{Method: "POST", Path: path, Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
					if err != nil {
						return resizeError(err, str(s, "kind"))
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Resize to %s started (%s). New price %s a month once it finishes.\n", strings.ToUpper(size), firstNonEmpty(str(r.Data, "status"), "queued"), money(r.Data, "monthly_price_new"))
					c.Printf("Follow it with: hostwolf apps servers get %s\n", str(s, "uuid"))
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"cancel", "rm"}, Short: "Delete a server for good (shows what goes; --confirm to go ahead)",
				Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Long: `Deletes a purchased app server, database server or VPS: its billing stops and its apps, files
and data are removed. This cannot be undone.

<server> is the server's uuid, app server uuid, name or hostname. Without
--confirm nothing is deleted: it prints the server and its monthly price.
A server that still runs managed databases is refused unless you add
--delete-databases, which deletes those databases with it.

A VPS that has snapshots needs --keep-snapshots (they are kept and stay
billed; you can make a new VPS from them later) or --delete-snapshots (they
are deleted with the VPS). If your team has no paid server left, kept
snapshots are deleted after 7 days.`,
				Examples: []string{"hostwolf apps servers delete my-server", "hostwolf apps servers delete my-server --confirm",
					"hostwolf apps servers delete my-server --confirm --delete-databases",
					"hostwolf apps servers delete my-vps --confirm --keep-snapshots"},
				Flags: func(f *flagSet) {
					confirmFlag(f, "Delete the server for good")
					f.Bool("yes", false, "Same as --confirm")
					f.Bool("at-period-end", false, "Cancel at the end of the billing period instead of deleting now")
					f.Bool("delete-databases", false, "Also delete the managed databases running on the server")
					f.Bool("keep-snapshots", false, "VPS: keep its snapshots (they stay billed)")
					f.Bool("delete-snapshots", false, "VPS: delete its snapshots with it")
				},
				Run: func(c *Ctx) error {
					if c.Bool("keep-snapshots") && c.Bool("delete-snapshots") {
						return usagef("use --keep-snapshots or --delete-snapshots, not both")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolvePurchased(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") && !c.Bool("yes") {
						msg := "Not deleted. Run the same command with --confirm to delete it for good."
						if c.Bool("at-period-end") {
							msg = "Not cancelled. Run the same command with --confirm to cancel it at the end of the billing period."
						}
						if c.JSON {
							if err := printJSON(c, map[string]any{"deleted": false, "confirm_required": true, "server": s}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						kind := map[string]string{"app": "App server", "vps": "VPS", "database": "Database server", "storage": "Storage server"}[serverKindText(s)]
						if c.Bool("at-period-end") {
							c.Printf("This would cancel at the end of the billing period:\n")
						} else {
							c.Printf("This would delete, for good:\n")
						}
						kv(c, "  Server", firstNonEmpty(str(s, "name"), serverDisplayName(s), str(s, "uuid")), "  Hostname", str(s, "hostname"), "  Kind", firstNonEmpty(kind, str(s, "kind")),
							"  Size", strings.ToUpper(str(s, "size")), "  City", str(s, "city"), "  Price", money(s, "monthly_price")+" a month")
						if c.Bool("at-period-end") {
							c.Printf("It keeps running until the end of the billing period.\n")
							c.Printf("A server paid from account credit is billed per started hour and has no period; delete it immediately instead.\n")
						}
						if c.Bool("delete-databases") {
							c.Printf("and the managed databases running on it.\n")
						}
						if n, ok := num(s, "snapshot_count"); ok && n > 0 {
							switch {
							case c.Bool("keep-snapshots"):
								c.Printf("Its %d snapshot(s) are kept and stay billed.\n", int(n))
							case c.Bool("delete-snapshots"):
								c.Printf("and its %d snapshot(s).\n", int(n))
							default:
								c.Printf("It has %d snapshot(s): add --keep-snapshots or --delete-snapshots.\n", int(n))
							}
						}
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					body := map[string]any{"confirm": true}
					if c.Bool("at-period-end") {
						body["at_period_end"] = true
					}
					if c.Bool("delete-databases") {
						body["delete_databases"] = true
					}
					switch {
					case c.Bool("keep-snapshots"):
						body["snapshots"] = "keep"
					case c.Bool("delete-snapshots"):
						body["snapshots"] = "delete"
					}
					// Idempotent: deleting twice answers with the same server, so retries are safe.
					r, err := cl.Do(Req{Method: "DELETE", Path: "/servers/" + pe(str(s, "uuid")), Body: body, Idempotent: true})
					if err != nil {
						var ae *APIError
						if errors.As(err, &ae) && ae.Status == 409 && str(ae.Body, "error_code") == "databases_on_server" {
							return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nNothing was deleted. Add --delete-databases to delete those databases with the server.", ae.Message)}
						}
						if errors.As(err, &ae) && apiCode(ae) == "snapshots_choice_required" {
							if c.JSON {
								_ = printJSON(c, ae.Body)
							}
							n, price := snapshotsChoice(ae.Body)
							what := "This VPS has snapshots"
							if n > 0 {
								what = fmt.Sprintf("This VPS has %d snapshot(s)", n)
							}
							if price != "" {
								what += fmt.Sprintf(" (%s a month)", price)
							}
							return &ExitError{Code: exitConfirm, Msg: what + ".\nNothing was deleted. Add --keep-snapshots to keep them (they stay billed) or --delete-snapshots to delete them with the VPS."}
						}
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Info("%s", firstNonEmpty(str(r.Data, "message"), "The server is being deleted."))
					c.Info("%s: %s", firstNonEmpty(str(r.Data, "server.name"), serverDisplayName(s)), firstNonEmpty(str(r.Data, "server.status"), "deleting"))
					return nil
				},
			},
			{
				Name: "traffic", Short: "Outbound traffic this month and what it costs so far", Args: "[server]", MaxArgs: 1,
				Flags: func(f *flagSet) { f.String("month", "", "Month (YYYY-MM, UTC); default this month") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					q := url.Values{}
					if m := c.String("month"); m != "" {
						q.Set("month", m)
					}
					path := "/hostwolf/traffic"
					if c.Arg(0) != "" {
						s, err := resolvePurchased(cl, c.Arg(0))
						if err != nil {
							return err
						}
						path = "/hostwolf/servers/" + pe(str(s, "uuid")) + "/traffic"
					}
					d, err := cl.Get(path, q)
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
		},
	}
}

// ---- private network ----------------------------------------------------------------

func appsPrivateNetworkCmd() *Command {
	return &Command{
		Name: "private-network", Aliases: []string{"private", "pn"}, Short: "Your team's private network between its own servers", Default: "get",
		Long: `Your team's servers (app servers, database servers, VPS and autoscaled copies)
are joined in one encrypted private network, across cities.
Each server gets a private address in your team's own 100.64.x.0/24 range and
a private hostname (s<id>.private.app.hostwolf.net, v<id>.private.app.hostwolf.net
for a VPS). Only your own team's servers can join. It is on by default and
costs nothing.`,
		Sub: []*Command{
			{
				Name: "get", Aliases: []string{"show", "status"}, Short: "Show whether it is on, its range and each server's private address", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/hostwolf/private-network", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					printPrivateNetwork(c, d)
					return nil
				},
			},
			{
				Name: "on", Aliases: []string{"enable"}, Short: "Turn the private network on (free; your servers join within a few minutes)", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Send("PUT", "/hostwolf/private-network", map[string]any{"enabled": true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Info("The private network is on. Your servers join it within a few minutes.")
					printPrivateNetwork(c, d)
					return nil
				},
			},
			{
				Name: "off", Aliases: []string{"disable"}, Short: "Turn the private network off (--confirm to go ahead)", MaxArgs: 0,
				Long: `Every server leaves the private network: its private address and private
hostname are removed. Apps that connect to another of your servers or to a
database over a private hostname or address lose those connections; switch
them to the public hostnames first. Without --confirm nothing is changed.`,
				Examples: []string{"hostwolf apps private-network off", "hostwolf apps private-network off --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Turn the private network off") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						cur, err := cl.Get("/hostwolf/private-network", nil)
						if err != nil {
							return err
						}
						msg := "Not done. Run the same command with --confirm to turn the private network off."
						if c.JSON {
							if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "private_network": cur}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						if !boolean(cur, "enabled") {
							c.Info("The private network is already off.")
							return nil
						}
						n := len(list(field(cur, "servers")))
						c.Printf("This would turn the private network off for %d server(s) in %s.\n", n, str(cur, "network"))
						c.Printf("Their private addresses and private hostnames are removed, and apps that\n")
						c.Printf("connect over the private network lose those connections.\n")
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					d, err := cl.Send("PUT", "/hostwolf/private-network", map[string]any{"enabled": false})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Info("The private network is off. Your servers are leaving it.")
					printPrivateNetwork(c, d)
					return nil
				},
			},
		},
	}
}

func printPrivateNetwork(c *Ctx, d any) {
	state := "off"
	if boolean(d, "enabled") {
		state = "on"
	}
	kv(c, "Private network", state, "Network", str(d, "network"))
	var rows [][]string
	for _, s := range list(field(d, "servers")) {
		rows = append(rows, []string{serverDisplayName(s), str(s, "kind"), firstNonEmpty(str(s, "private_ip"), "-"), firstNonEmpty(str(s, "private_hostname"), "-"), str(s, "status")})
	}
	if len(rows) > 0 {
		c.Println()
	}
	table(c, []string{"NAME", "KIND", "PRIVATE IP", "PRIVATE HOSTNAME", "STATUS"}, rows)
}

func validSize(s string) bool { _, ok := sizeRanks[s]; return ok }

// hardwareText is the real hardware of one server or one size in one city, in
// the units the operating system shows: GiB (1 GiB = 1,073,741,824 bytes) of
// RAM and disk. It is empty when the API gave no hardware (never a guess from
// the size's smallest configuration). The disk is the device; partitions and
// the filesystem use some of it.
func hardwareText(h any) string {
	cpu, ok1 := num(h, "cpu")
	ram, ok2 := num(h, "ram_mb")
	disk, ok3 := num(h, "disk_bytes")
	if !ok1 || !ok2 || !ok3 || cpu <= 0 || ram <= 0 || disk <= 0 {
		return ""
	}
	class := ""
	if c, _ := field(h, "cpu_class").(string); c == "shared" || c == "dedicated" {
		class = " (" + c + ")"
	}
	return fmt.Sprintf("%g vCPU%s, %s GiB RAM, %s GiB disk", cpu, class, trimGiB(ram/1024), trimGiB(disk/1073741824))
}

// trimGiB prints at most one decimal: 80, 38.1.
func trimGiB(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.1f", v), "0"), ".")
}

// hardwareShort fits a table cell: "2 vCPU · 4 GiB · 80 GiB".
func hardwareShort(h any) string {
	t := hardwareText(h)
	if t == "" {
		return "-"
	}
	t = strings.Replace(t, " RAM", "", 1)
	t = strings.Replace(t, " disk", "", 1)
	return strings.ReplaceAll(t, ", ", " · ")
}

// citySlug is the city key of a city name: lowercase, words joined by "-"
// ("New York / New Jersey" -> "new-york-new-jersey").
func citySlug(city string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(city)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case r > 127 && unicode.IsLetter(r):
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// cityKeyOf is the city key for an API region id: the id itself when it is
// already a city key, else the key made from the city name. An old
// "provider:location" id is never shown to customers.
func groupsText(region any) string {
	var parts []string
	for _, g := range list(field(region, "placement_groups")) {
		if s, ok := g.(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

func cityKeyOf(id, city string) string {
	if id != "" && !strings.Contains(id, ":") {
		return id
	}
	return citySlug(city)
}

// cityKey is the city key of an object with "region" and "city" fields.
func cityKey(v any) string { return cityKeyOf(str(v, "region"), str(v, "city")) }

// cityText is the city name of an object, falling back to its city key.
func cityText(v any) string { return firstNonEmpty(str(v, "city"), cityKey(v), "-") }

func pickRegion(regions []any, want string) (any, error) {
	var avail []any
	for _, r := range regions {
		if boolean(r, "available") && field(r, "monthly_price") != nil {
			avail = append(avail, r)
		}
	}
	if want == "" {
		if len(avail) == 0 {
			return nil, errors.New("no city has this size in stock right now; try another size or later")
		}
		best := avail[0]
		for _, r := range avail[1:] {
			a, _ := num(r, "monthly_price")
			b, _ := num(best, "monthly_price")
			if a < b {
				best = r
			}
		}
		return best, nil
	}
	w := strings.ToLower(want)
	var hits []any
	for _, r := range regions {
		if strings.ToLower(str(r, "id")) == w {
			hits = []any{r}
			break
		}
		if strings.ToLower(str(r, "city")) == w || citySlug(str(r, "city")) == citySlug(want) || strings.HasSuffix(strings.ToLower(str(r, "id")), ":"+w) {
			hits = append(hits, r)
		}
	}
	if len(hits) == 0 {
		return nil, &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: no city %q. See 'hostwolf apps servers regions'.", want)}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, _ := num(hits[i], "monthly_price")
		b, _ := num(hits[j], "monthly_price")
		return a < b
	})
	for _, r := range hits {
		if boolean(r, "available") && field(r, "monthly_price") != nil {
			return r, nil
		}
	}
	return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s is sold out for this size right now. See 'hostwolf apps servers regions'.", str(hits[0], "city"))}
}

func signedMoney(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	if f >= 0 {
		return fmt.Sprintf("+$%.2f", f)
	}
	return fmt.Sprintf("-$%.2f", -f)
}

func yesOnly(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// printGeneric prints any JSON object as key/value lines (nested values as JSON).
func printGeneric(c *Ctx, d any) {
	m, ok := d.(map[string]any)
	if !ok {
		b, _ := json.MarshalIndent(d, "", "  ")
		c.Println(string(b))
		return
	}
	var pairs []string
	for _, k := range sortedKeys(m) {
		pairs = append(pairs, k, str(m, k))
	}
	kv(c, pairs...)
}

// ---- applications -------------------------------------------------------------------

func appsListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls"}, Short: "List your apps", MaxArgs: 0,
		Flags: func(f *flagSet) { f.String("tag", "", "Only apps with this tag") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{}
			if t := c.String("tag"); t != "" {
				q.Set("tag", t)
			}
			d, err := cl.Get("/applications", q)
			if err != nil {
				return err
			}
			apps := list(d)
			if c.String("tag") == "" {
				apps = withComposeServices(cl, apps)
			}
			if c.JSON {
				return printJSON(c, apps)
			}
			var rows [][]string
			for _, a := range apps {
				rows = append(rows, []string{str(a, "uuid"), str(a, "name"), str(a, "status"), firstDomain(str(a, "fqdn"))})
			}
			table(c, []string{"UUID", "NAME", "STATUS", "URL"}, rows)
			return nil
		},
	}
}

// withComposeServices adds the Compose services of the team (type "service" in /resources, which /applications leaves out) to the list of apps.
// A /resources answer that fails leaves the list as it was.
func withComposeServices(cl *Client, apps []any) []any {
	d, err := cl.Get("/resources", nil)
	if err != nil {
		return apps
	}
	seen := map[string]bool{}
	for _, a := range apps {
		seen[str(a, "uuid")] = true
	}
	for _, r := range list(d) {
		if str(r, "type") == "service" && !seen[str(r, "uuid")] {
			apps = append(apps, r)
		}
	}
	return apps
}

func firstDomain(fqdn string) string {
	d := strings.Split(fqdn, ",")[0]
	return strings.TrimSpace(d)
}

func appsGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show one app", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, a)
			}
			repo := str(a, "git_repository")
			if b := str(a, "git_branch"); repo != "" && b != "" {
				repo += " (" + b + ")"
			}
			kv(c, "UUID", str(a, "uuid"), "Name", str(a, "name"), "Status", str(a, "status"), "Domains", strings.ReplaceAll(str(a, "fqdn"), ",", ", "),
				"Repository", repo, "Commit", str(a, "git_commit_sha"), "Build", str(a, "build_pack"), "Image", str(a, "docker_registry_image_name"),
				"Ports", str(a, "ports_exposes"), "Created", str(a, "created_at"), "Updated", str(a, "updated_at"))
			return nil
		},
	}
}

func appsDeployCmd() *Command {
	return &Command{
		Name: "deploy", Short: "Build and deploy an app; --follow streams the build log", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps deploy my-app --follow", "hostwolf apps deploy my-app --force"},
		Flags: func(f *flagSet) {
			f.Bool("force", false, "Rebuild without the build cache")
			f.Bool("follow", false, "Stream the build log until the deployment finishes (exit 1 if it fails)")
			f.Bool("f", false, "Same as --follow")
			f.Bool("wait", false, "Wait until the deployment finishes, without the log")
			f.String("timeout", "30m", "Longest wait with --follow/--wait")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			q := url.Values{}
			if c.Bool("force") {
				q.Set("force", "true")
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/applications/" + pe(str(a, "uuid")) + "/start", Query: q})
			if err != nil {
				return err
			}
			dep := str(r.Data, "deployment_uuid")
			follow, wait := c.Bool("follow") || c.Bool("f"), c.Bool("wait")
			if c.JSON && !follow && !wait {
				return printJSON(c, r.Data)
			}
			if dep == "" {
				c.Info("%s", firstNonEmpty(str(r.Data, "message"), "Deployment queued."))
				return nil
			}
			if !c.JSON {
				c.Info("Deployment %s queued for %s.", dep, str(a, "name"))
			}
			if !follow && !wait {
				c.Info("Follow it with: hostwolf apps deployments %s --follow %s", str(a, "name"), dep)
				return nil
			}
			return followDeployment(c, cl, dep, follow, c.String("timeout"))
		},
	}
}

// followDeployment polls a deployment and prints new log lines until it ends.
func followDeployment(c *Ctx, cl *Client, dep string, showLog bool, timeout string) error {
	limit, err := time.ParseDuration(timeout)
	if err != nil {
		return usagef("--timeout must be a duration like 30m")
	}
	deadline := time.Now().Add(limit)
	printed, last := 0, ""
	var d any
	for {
		d, err = cl.Get("/deployments/"+pe(dep), nil)
		if err != nil && !(isNotFound(err) && last == "") {
			return err
		}
		if d != nil {
			status := str(d, "status")
			if showLog && !c.JSON {
				lines := deploymentLines(d)
				for _, l := range lines[min(printed, len(lines)):] {
					c.Println(l)
				}
				printed = max(printed, len(lines))
			}
			if status != last && !c.JSON {
				c.Info("Status: %s", status)
				last = status
			}
			switch status {
			case "finished":
				if c.JSON {
					return printJSON(c, d)
				}
				c.Info("Deployed.")
				return nil
			case "failed", "cancelled", "cancelled-by-user":
				if c.JSON {
					_ = printJSON(c, d)
				} else if !showLog {
					lines := deploymentLines(d)
					for _, l := range lines[max(0, len(lines)-15):] {
						c.Info("%s", l)
					}
				}
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: deployment %s %s.", dep, status)}
			}
		}
		if time.Now().After(deadline) {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: deployment %s is still %s after %s.", dep, last, timeout)}
		}
		cl.Sleep(3 * time.Second)
	}
}

func deploymentLines(d any) []string {
	raw := field(d, "logs")
	var entries []any
	switch t := raw.(type) {
	case string:
		if t == "" {
			return nil
		}
		if err := json.Unmarshal([]byte(t), &entries); err != nil {
			return strings.Split(t, "\n")
		}
	case []any:
		entries = t
	}
	var out []string
	for _, e := range entries {
		if boolean(e, "hidden") {
			continue
		}
		for _, l := range strings.Split(strings.TrimRight(str(e, "output"), "\n"), "\n") {
			out = append(out, l)
		}
	}
	return out
}

func appsDeploymentsCmd() *Command {
	return &Command{
		Name: "deployments", Sub: []*Command{appsDeploymentCancelCmd()}, Short: "Recent deployments of an app, or one deployment's log", Args: "<app> [deployment]", MinArgs: 1, MaxArgs: 2,
		Flags: func(f *flagSet) {
			f.Int("limit", 10, "How many deployments to list")
			f.Bool("follow", false, "With a deployment: stream its log until it finishes")
			f.String("timeout", "30m", "Longest wait with --follow")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			if dep := c.Arg(1); dep != "" {
				if c.Bool("follow") {
					return followDeployment(c, cl, dep, true, c.String("timeout"))
				}
				d, err := cl.Get("/deployments/"+pe(dep), nil)
				if err != nil {
					return err
				}
				if c.JSON {
					return printJSON(c, d)
				}
				for _, l := range deploymentLines(d) {
					c.Println(l)
				}
				c.Info("Status: %s", str(d, "status"))
				return nil
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get("/deployments/applications/"+pe(str(a, "uuid")), url.Values{"skip": {"0"}, "take": {fmt.Sprint(c.Int("limit"))}})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, x := range list(field(d, "deployments")) {
				commit := str(x, "commit")
				if len(commit) > 7 {
					commit = commit[:7]
				}
				rows = append(rows, []string{str(x, "deployment_uuid"), str(x, "status"), commit, str(x, "created_at")})
			}
			table(c, []string{"DEPLOYMENT", "STATUS", "COMMIT", "STARTED"}, rows)
			return nil
		},
	}
}

func appsUsageCmd() *Command {
	return &Command{
		Name: "usage", Short: "Show an app's live use: containers, network, disk and its own layer", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Long: `Reads the numbers from the app's own server when you ask.

Network and disk totals count since each container started. Writable layer is
what the containers wrote to their own disk layer. An app that is not on a
Hostwolf app server answers 404; if the numbers cannot be read right now the
answer is 503.`,
		Examples: []string{"hostwolf apps usage my-app", "hostwolf apps usage my-app --json"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/usage", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			table(c, []string{"METRIC", "VALUE"}, [][]string{
				{"Containers", str(d, "containers")},
				{"Network received", byteCell(d, "network_rx_bytes")},
				{"Network sent", byteCell(d, "network_tx_bytes")},
				{"Disk read", byteCell(d, "disk_read_bytes")},
				{"Disk written", byteCell(d, "disk_write_bytes")},
				{"Writable layer", byteCell(d, "writable_layer_bytes")},
				{"Server", str(d, "server_uuid")},
				{"Read at", str(d, "read_at")},
			})
			return nil
		},
	}
}

func byteCell(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return "-"
	}
	return bytesHuman(f)
}

func appsLogsCmd() *Command {
	return &Command{
		Name: "logs", Short: "Show an app's container logs; --follow keeps streaming new lines", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Long: `Needs an API token with the read:sensitive permission.

--kept reads the logs the app keeps (every app on a Hostwolf app server keeps them, for 7 days, at most 100 lines). --search is the text to find (at most 200 characters). --since drops older lines: a duration such as 2h, or an RFC3339 time.`,
		Examples: []string{"hostwolf apps logs my-app -n 200", "hostwolf apps logs my-app --follow", "hostwolf apps logs my-app --kept --search error --since 2h"},
		Flags: func(f *flagSet) {
			f.Int("lines", 100, "How many recent lines")
			f.Int("n", 0, "Same as --lines")
			f.Bool("follow", false, "Keep printing new lines (Ctrl-C to stop)")
			f.Bool("f", false, "Same as --follow")
			f.Bool("timestamps", false, "Show each line's timestamp")
			f.String("interval", "2s", "How often --follow asks for new lines")
			f.Bool("kept", false, "Search the logs this app keeps (7 days, at most 100 lines) instead of the live output")
			f.String("search", "", "With --kept, text to find (at most 200 characters)")
			f.String("since", "", "With --kept, drop lines older than this duration (2h) or RFC3339 time")
		},
		Run: func(c *Ctx) error {
			if err := checkKeptLogFlags(c); err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if c.Bool("kept") {
				return appsKeptLogs(c, cl, a)
			}
			n := c.Int("lines")
			if c.IsSet("n") {
				n = c.Int("n")
			}
			follow := c.Bool("follow") || c.Bool("f")
			interval, err := time.ParseDuration(c.String("interval"))
			if err != nil || interval < 500*time.Millisecond {
				return usagef("--interval must be a duration of at least 500ms")
			}
			path := "/applications/" + pe(str(a, "uuid")) + "/logs"
			fetch := func(lines int) ([]string, error) {
				d, err := cl.Get(path, url.Values{"lines": {fmt.Sprint(lines)}, "show_timestamps": {"true"}})
				if err != nil {
					return nil, err
				}
				text := str(d, "logs")
				if text == "" {
					return nil, nil
				}
				return strings.Split(strings.TrimRight(text, "\n"), "\n"), nil
			}
			lines, err := fetch(n)
			if err != nil {
				return err
			}
			if c.JSON && !follow {
				return printJSON(c, map[string]any{"application_uuid": str(a, "uuid"), "lines": lines})
			}
			show := func(l string) {
				if c.JSON {
					_ = printJSON(c, map[string]any{"line": l})
					return
				}
				if !c.Bool("timestamps") {
					if ts, rest, ok := strings.Cut(l, " "); ok && looksLikeTimestamp(ts) {
						l = rest
					}
				}
				c.Println(l)
			}
			lastTS := ""
			for _, l := range lines {
				show(l)
				if ts, _, _ := strings.Cut(l, " "); looksLikeTimestamp(ts) {
					lastTS = ts
				}
			}
			if !follow {
				return nil
			}
			seen := map[string]bool{}
			for _, l := range lines {
				seen[l] = true
			}
			for {
				cl.Sleep(interval)
				fresh, err := fetchFresh(fetch, seen)
				if err != nil {
					var ae *APIError
					if errors.As(err, &ae) && ae.Status == 400 {
						// "Application is not running." while it restarts.
						continue
					}
					return err
				}
				for _, l := range fresh {
					ts, _, _ := strings.Cut(l, " ")
					if looksLikeTimestamp(ts) && lastTS != "" && ts < lastTS {
						continue
					}
					if seen[l] {
						continue
					}
					seen[l] = true
					show(l)
					if looksLikeTimestamp(ts) {
						lastTS = ts
					}
				}
				if len(seen) > 20000 {
					seen = map[string]bool{}
					for _, l := range fresh {
						seen[l] = true
					}
				}
			}
		},
	}
}

// fetchFresh reads the newest page of log lines. A burst of more than a page between two polls used to lose the oldest
// lines (found live 2026-10-23: 499 of 1000), so while the page is full and none of its lines was shown before it asks for
// more (the API serves up to followMaxLines).
func fetchFresh(fetch func(int) ([]string, error), seen map[string]bool) ([]string, error) {
	want := 500
	fresh, err := fetch(want)
	for err == nil && len(fresh) >= want && want < followMaxLines && !anySeen(fresh, seen) {
		want *= 4
		if want > followMaxLines {
			want = followMaxLines
		}
		fresh, err = fetch(want)
	}
	return fresh, err
}

func anySeen(lines []string, seen map[string]bool) bool {
	for _, l := range lines {
		if seen[l] {
			return true
		}
	}
	return false
}

func checkKeptLogFlags(c *Ctx) error {
	kept := c.Bool("kept")
	if (c.IsSet("search") || c.IsSet("since")) && !kept {
		return usagef("--search and --since need --kept")
	}
	if kept && (c.Bool("follow") || c.Bool("f")) {
		return usagef("--follow cannot be used with --kept")
	}
	if kept && c.IsSet("search") && len([]rune(c.String("search"))) > 200 {
		return usagef("--search must be at most 200 characters")
	}
	if kept && c.IsSet("since") {
		if _, err := keptSince(c.String("since")); err != nil {
			return err
		}
	}
	return nil
}

// keptSince turns --since into an RFC3339 time. A duration such as 2h is measured back from now.
func keptSince(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", usagef("--since must be a duration like 2h or 7d, or an RFC3339 time")
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 && n <= 366 {
			return time.Now().UTC().Add(-time.Duration(n) * 24 * time.Hour).Format(time.RFC3339), nil
		}
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return "", usagef("--since must be a duration like 2h or 7d, or an RFC3339 time")
	}
	return time.Now().UTC().Add(-d).Format(time.RFC3339), nil
}

func appsKeptLogs(c *Ctx, cl *Client, a any) error {
	q := url.Values{}
	if c.IsSet("search") {
		q.Set("search", c.String("search"))
	}
	if c.IsSet("since") {
		since, err := keptSince(c.String("since"))
		if err != nil {
			return err
		}
		q.Set("since", since)
	}
	var query url.Values
	if len(q) > 0 {
		query = q
	}
	d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/logs/archive", query)
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Kept %s days\n", firstNonEmpty(str(d, "retention_days"), "7"))
	if boolean(d, "truncated") {
		c.Printf("Cut at 100 lines.\n")
	}
	var rows [][]string
	for _, line := range list(field(d, "logs")) {
		rows = append(rows, []string{str(line, "timestamp"), str(line, "container"), str(line, "message")})
	}
	table(c, []string{"TIME", "CONTAINER", "MESSAGE"}, rows)
	return nil
}

// followMaxLines is the most lines the logs API returns in one call.
const followMaxLines = 10000

var tsRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}`)

func looksLikeTimestamp(s string) bool { return tsRe.MatchString(s) }

func appsRestartCmd() *Command {
	return &Command{
		Name: "restart", Short: "Restart an app's containers without rebuilding", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			return appAction(c, "restart", "Restart queued for %s.")
		},
	}
}

func appsStartCmd() *Command {
	return &Command{
		Name: "start", Short: "Start a stopped app again without rebuilding it", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Long: `Starts the app from its last built version, like restart does for a running app. Nothing is built.
If the app was never built, deploy it instead: hostwolf apps deploy <app>.`,
		Run: func(c *Ctx) error {
			return appAction(c, "restart", "Starting %s.")
		},
	}
}

func appsStopCmd() *Command {
	return &Command{
		Name: "stop", Short: "Stop an app (it stays offline until you deploy it again)", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			return appAction(c, "stop", "Stopping %s.")
		},
	}
}

func appAction(c *Ctx, action, done string) error {
	cl, err := c.apps()
	if err != nil {
		return err
	}
	a, err := resolveApp(cl, c.Arg(0))
	if err != nil {
		return err
	}
	d, err := cl.Send("POST", "/applications/"+pe(str(a, "uuid"))+"/"+action, nil)
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf(done+"\n", str(a, "name"))
	if dep := str(d, "deployment_uuid"); dep != "" {
		c.Printf("Deployment %s\n", dep)
	}
	return nil
}

func appsRollbackCmd() *Command {
	return &Command{
		Name: "rollback", Short: "List the images you can roll back to, or roll back to one", Args: "<app> [tag]", MinArgs: 1, MaxArgs: 2,
		Examples: []string{"hostwolf apps rollback my-app", "hostwolf apps rollback my-app 3f2a9c1 --follow"},
		Flags: func(f *flagSet) {
			f.Bool("follow", false, "Stream the rollback deployment's log")
			f.String("timeout", "30m", "Longest wait with --follow")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			base := "/applications/" + pe(str(a, "uuid"))
			if c.Arg(1) == "" {
				d, err := cl.Get(base+"/rollback-images", nil)
				if err != nil {
					return err
				}
				if c.JSON {
					return printJSON(c, d)
				}
				var rows [][]string
				for _, im := range list(field(d, "images")) {
					cur := ""
					if boolean(im, "is_current") {
						cur = "running"
					}
					rows = append(rows, []string{str(im, "tag"), str(im, "created_at"), cur})
				}
				table(c, []string{"TAG", "CREATED", ""}, rows)
				if len(rows) > 0 {
					c.Info("Roll back with: hostwolf apps rollback %s <tag>", str(a, "name"))
				}
				return nil
			}
			d, err := cl.Send("POST", base+"/rollback", map[string]any{"tag": c.Arg(1)})
			if err != nil {
				return err
			}
			dep := str(d, "deployment_uuid")
			if c.Bool("follow") && dep != "" {
				c.Info("Rollback deployment %s queued.", dep)
				return followDeployment(c, cl, dep, true, c.String("timeout"))
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Rolling %s back to %s. Deployment %s\n", str(a, "name"), c.Arg(1), dep)
			return nil
		},
	}
}

// ---- environment variables ----------------------------------------------------------

func appsEnvCmd() *Command {
	return &Command{
		Name: "env", Aliases: []string{"envs", "config"}, Short: "An app's environment variables: get, set, unset", Default: "get",
		Sub: []*Command{
			{
				Name: "get", Aliases: []string{"list", "ls"}, Short: "Show variables (values need a token with read:sensitive)", Args: "<app> [KEY]", MinArgs: 1, MaxArgs: 2,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					a, err := resolveApp(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/envs", nil)
					if err != nil {
						return err
					}
					items := list(d)
					hideShownOnce(items)
					if key := c.Arg(1); key != "" {
						var hit []any
						for _, e := range items {
							if str(e, "key") == key && !boolean(e, "is_preview") {
								hit = append(hit, e)
							}
						}
						if len(hit) == 0 {
							return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s has no variable %s.", str(a, "name"), key)}
						}
						if c.JSON {
							return printJSON(c, hit[0])
						}
						c.Println(envValue(hit[0]))
						return nil
					}
					if c.JSON {
						return printJSON(c, d)
					}
					for _, e := range items {
						if boolean(e, "is_preview") {
							continue
						}
						c.Printf("%s=%s\n", str(e, "key"), envValue(e))
					}
					return nil
				},
			},
			{
				Name: "set", Short: "Create or change variables (KEY=VALUE …); redeploy to apply", Args: "<app> KEY=VALUE...", MinArgs: 2, MaxArgs: -1,
				Examples: []string{"hostwolf apps env set my-app NODE_ENV=production LOG_LEVEL=info", "hostwolf apps env set my-app API_KEY=@secret.txt"},
				Long:     "A value of @file reads the value from a file (trailing newline removed).",
				Flags: func(f *flagSet) {
					f.Bool("build", false, "Also make them available at build time")
					f.Bool("literal", false, "Don't expand $VARS inside the values")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					a, err := resolveApp(cl, c.Arg(0))
					if err != nil {
						return err
					}
					base := "/applications/" + pe(str(a, "uuid")) + "/envs"
					// New variables are runtime-only unless --build (the API's default is build time too, which bakes
					// values such as secrets into the image: found live 2026-10-19). Existing ones keep their setting.
					existing := map[string]map[string]any{}
					if cur, err := cl.Get(base, nil); err == nil {
						for _, e := range list(cur) {
							if row, ok := e.(map[string]any); ok && !boolean(e, "is_preview") {
								existing[str(e, "key")] = row
							}
						}
					}
					// What changes on an existing variable: only the value and the flags asked for
					// (the bulk route also resets is_literal when the caller does not send it).
					patchBody := func(v string) map[string]any {
						body := map[string]any{"value": v}
						if c.Bool("build") {
							body["is_buildtime"] = true
						}
						if c.Bool("literal") {
							body["is_literal"] = true
						}
						return body
					}
					var bulk []map[string]any
					keys := make([]string, 0, len(c.Args)-1)
					for _, kvp := range c.Args[1:] {
						k, v, ok := strings.Cut(kvp, "=")
						if !ok || k == "" {
							return usagef("%q is not KEY=VALUE", kvp)
						}
						if strings.HasPrefix(v, "@") {
							b, err := readFile(v[1:])
							if err != nil {
								return err
							}
							v = strings.TrimRight(string(b), "\r\n")
						}
						keys = append(keys, k)
						item := map[string]any{"key": k, "value": v}
						if c.Bool("build") {
							item["is_buildtime"] = true
						} else if _, exists := existing[k]; !exists {
							item["is_buildtime"] = false
						}
						if c.Bool("literal") {
							item["is_literal"] = true
						}
						if row, exists := existing[k]; exists {
							// One request per variable, by its uuid: a partial update that never
							// touches the flags the command does not mention.
							ref := str(row, "uuid")
							if ref == "" {
								ref = k
							}
							if _, err := cl.Send("PATCH", base+"/"+pe(ref), patchBody(v)); err != nil {
								var ae *APIError
								if !errors.As(err, &ae) || ae.Status != 404 {
									return err
								}
								// The variable vanished, or the panel predates the per-variable
								// route: the bulk upsert answers both.
								bulk = append(bulk, item)
							}
							continue
						}
						if _, err := cl.Send("POST", base, item); err != nil {
							var ae *APIError
							if !errors.As(err, &ae) || ae.Status != 409 {
								return err
							}
							// Created between the listing and this call: update it instead.
							if _, err := cl.Send("PATCH", base+"/"+pe(k), patchBody(v)); err != nil {
								var ae *APIError
								if !errors.As(err, &ae) || ae.Status != 404 {
									return err
								}
								bulk = append(bulk, item)
							}
						}
					}
					if len(bulk) > 0 {
						if _, err := cl.Send("PATCH", base+"/bulk", map[string]any{"data": bulk}); err != nil {
							return err
						}
					}
					if c.JSON {
						cur, err := cl.Get(base, nil)
						if err != nil {
							return err
						}
						want := map[string]bool{}
						for _, k := range keys {
							want[k] = true
						}
						rows := []any{}
						for _, e := range list(cur) {
							if want[str(e, "key")] && !boolean(e, "is_preview") {
								rows = append(rows, e)
							}
						}
						return printJSON(c, rows)
					}
					c.Printf("Set %s on %s. Deploy or restart the app for it to see them: hostwolf apps restart %s\n", strings.Join(keys, ", "), str(a, "name"), str(a, "name"))
					return nil
				},
			},
			{
				Name: "unset", Aliases: []string{"rm", "delete"}, Short: "Remove variables by key", Args: "<app> KEY...", MinArgs: 2, MaxArgs: -1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					a, err := resolveApp(cl, c.Arg(0))
					if err != nil {
						return err
					}
					base := "/applications/" + pe(str(a, "uuid")) + "/envs"
					d, err := cl.Get(base, nil)
					if err != nil {
						return err
					}
					removed, missing := []string{}, []string{}
					for _, key := range c.Args[1:] {
						found := false
						rows := list(d)
						sort.SliceStable(rows, func(i, j int) bool { return !boolean(rows[i], "is_preview") && boolean(rows[j], "is_preview") })
						for _, e := range rows {
							if str(e, "key") == key {
								// Deleting the runtime row also deletes its preview twin, so the twin's own DELETE answers 404: that is done, not an error.
								if _, err := cl.Send("DELETE", base+"/"+pe(str(e, "uuid")), nil); err != nil {
									var ae *APIError
									if !(errors.As(err, &ae) && ae.Status == 404) {
										return err
									}
								}
								found = true
							}
						}
						if found {
							removed = append(removed, key)
						} else {
							missing = append(missing, key)
						}
					}
					if c.JSON {
						return printJSON(c, map[string]any{"removed": removed, "not_found": missing})
					}
					if len(removed) > 0 {
						c.Printf("Removed %s from %s. Deploy or restart the app to apply.\n", strings.Join(removed, ", "), str(a, "name"))
					}
					if len(missing) > 0 {
						c.Info("Not set: %s", strings.Join(missing, ", "))
					}
					return nil
				},
			},
		},
	}
}

func envValue(e any) string {
	if boolean(e, "is_shown_once") {
		return "(hidden: this variable is only shown once)"
	}
	v, ok := field(e, "value").(string)
	if !ok {
		return "(hidden: needs a token with read:sensitive)"
	}
	return v
}

// hideShownOnce drops the value of shown-once variables before --json prints
// them, should the API ever send one.
func hideShownOnce(items []any) {
	for _, e := range items {
		if m, ok := e.(map[string]any); ok && boolean(m, "is_shown_once") {
			delete(m, "value")
			delete(m, "real_value")
		}
	}
}

// ---- domains ------------------------------------------------------------------------

func appsDomainsCmd() *Command {
	return &Command{
		Name: "domains", Aliases: []string{"domain"}, Short: "An app's domains: list, add, remove, status, purge the edge cache, edge on/off", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List an app's domains, or every domain on a server", Args: "<app>", MaxArgs: 1,
				Flags: func(f *flagSet) { f.String("server", "", "List every domain on this server instead") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					if srv := c.String("server"); srv != "" {
						s, err := resolvePurchased(cl, srv)
						if err != nil {
							return err
						}
						id := firstNonEmpty(str(s, "server_uuid"), str(s, "uuid"))
						d, err := cl.Get("/servers/"+pe(id)+"/domains", nil)
						if err != nil {
							return err
						}
						if c.JSON {
							return printJSON(c, d)
						}
						var rows [][]string
						for _, x := range list(d) {
							for _, dom := range list(field(x, "domains")) {
								rows = append(rows, []string{fmt.Sprint(dom), str(x, "ip")})
							}
						}
						table(c, []string{"DOMAIN", "IP"}, rows)
						return nil
					}
					if c.Arg(0) == "" {
						return usagef("name an app, or use --server")
					}
					a, err := resolveApp(cl, c.Arg(0))
					if err != nil {
						return err
					}
					doms := splitDomains(str(a, "fqdn"))
					if c.JSON {
						return printJSON(c, map[string]any{"application_uuid": str(a, "uuid"), "domains": doms})
					}
					for _, d := range doms {
						c.Println(d)
					}
					if len(doms) == 0 {
						c.Info("%s has no domains.", str(a, "name"))
					}
					return nil
				},
			},
			{
				Name: "add", Short: "Add a domain to an app and print the DNS records to add; on the edge (billed) it needs --confirm", Args: "<app> <domain>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("no-edge", false, "Serve the domain directly from the server instead of through the Hostwolf edge (no edge caching or protection)")
					confirmFlag(f, "Add the domain on the Hostwolf edge, which is billed monthly")
				},
				Run: addCustomDomain,
			},
			{
				Name: "remove", Aliases: []string{"rm"}, Short: "Remove a domain from an app; needs --confirm", Args: "<app> <domain>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) { confirmFlag(f, "Remove the domain from this app") },
				Run:   removeCustomDomain,
			},
			{
				Name: "status", Short: "Show the edge, certificate and routing status of an app's domains, or of one domain", Args: "<app> [domain]", MinArgs: 1, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("refresh", false, "Check the verification TXT record, DNS and the certificate again now")
					f.Int("per-page", 0, "Domains per page (1-200); without --per-page and --page every domain is listed")
					f.Int("page", 1, "Page number, with --per-page")
				},
				Run: customDomainStatus,
			},
			{
				Name: "check", Aliases: []string{"verify"}, Short: "Check the verification TXT record, DNS and certificate of a domain again now", Args: "<app> [domain]", MinArgs: 1, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Int("per-page", 0, "Domains per page (1-200); without --per-page and --page every domain is listed")
					f.Int("page", 1, "Page number, with --per-page")
				},
				Run: func(c *Ctx) error { return customDomainStatusRefresh(c, true) },
			},
			{
				Name: "purge", Short: "Purge the edge cache of a domain (once a minute per domain)", Args: "<app> <domain>", MinArgs: 2, MaxArgs: 2,
				Run: purgeCustomDomain,
			},
			{
				Name: "edge", Short: "Turn the Hostwolf edge on (billed, needs --confirm) or off for a domain", Args: "<app> <domain> on|off", MinArgs: 3, MaxArgs: 3,
				Flags: func(f *flagSet) { confirmFlag(f, "Turn the edge on, which is billed monthly") },
				Run:   setCustomDomainEdge,
			},
		},
	}
}

func splitDomains(fqdn string) []string {
	out := []string{}
	for _, d := range strings.Split(fqdn, ",") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}

func normalizeDomain(d string) string {
	d = strings.TrimSpace(d)
	if !strings.Contains(d, "://") {
		d = "https://" + d
	}
	return strings.TrimRight(d, "/")
}

func changeDomains(c *Ctx, add bool) error {
	cl, err := c.apps()
	if err != nil {
		return err
	}
	a, err := resolveApp(cl, c.Arg(0))
	if err != nil {
		return err
	}
	want := normalizeDomain(c.Arg(1))
	cur := splitDomains(str(a, "fqdn"))
	var next []string
	found := false
	for _, d := range cur {
		if strings.EqualFold(strings.TrimRight(d, "/"), want) {
			found = true
			if !add {
				continue
			}
		}
		next = append(next, d)
	}
	switch {
	case add && found:
		c.Info("%s already has %s.", str(a, "name"), want)
		return nil
	case !add && !found:
		return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s has no domain %s.", str(a, "name"), want)}
	case add:
		next = append(next, want)
	}
	d, err := cl.Send("PATCH", "/applications/"+pe(str(a, "uuid")), map[string]any{"domains": strings.Join(next, ",")})
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	verb := "Added"
	if !add {
		verb = "Removed"
	}
	c.Printf("%s %s. Deploy or restart %s to apply: hostwolf apps restart %s\n", verb, want, str(a, "name"), str(a, "name"))
	return nil
}

// ---- custom domains on the Hostwolf edge ----------------------------------------------

const apexNote = "Your DNS provider must support CNAME flattening (ALIAS/ANAME) at the root of the domain; otherwise add www.%s and redirect the root to it."

// domainHost turns "https://www.shop.com/" into "www.shop.com".
func domainHost(d string) string {
	d = strings.TrimSpace(d)
	if i := strings.Index(d, "://"); i >= 0 {
		d = d[i+3:]
	}
	if i := strings.IndexAny(d, "/?#"); i >= 0 {
		d = d[:i]
	}
	return strings.ToLower(strings.TrimSuffix(d, "."))
}

func customDomainsPath(a any) string {
	return "/applications/" + pe(str(a, "uuid")) + "/custom-domains"
}

// customDomainsMissing reports whether the console has no custom-domains API at all
// (an older console): the list route itself answers 404.
func customDomainsMissing(cl *Client, a any) bool {
	_, err := cl.Get(customDomainsPath(a), nil)
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 404
}

func customDomainApp(c *Ctx) (*Client, any, error) {
	cl, err := c.apps()
	if err != nil {
		return nil, nil, err
	}
	a, err := resolveApp(cl, c.Arg(0))
	if err != nil {
		return nil, nil, err
	}
	return cl, a, nil
}

func printDNSRecords(c *Ctx, d any) {
	var rows [][]string
	for _, r := range list(field(d, "dns_records")) {
		req := "optional"
		if boolean(r, "required") {
			req = "required"
		}
		rows = append(rows, []string{str(r, "type"), str(r, "name"), str(r, "value"), req})
	}
	if len(rows) == 0 {
		return
	}
	table(c, []string{"TYPE", "NAME", "VALUE", "REQUIRED"}, rows)
	if boolean(d, "apex") {
		c.Println()
		c.Printf(apexNote+"\n", str(d, "domain"))
	}
}

// needEdgeConfirm asks before a domain goes on the edge, which starts monthly billing, and names the price from the public catalog.
func needEdgeConfirm(c *Ctx, cl *Client, what string) error {
	if c.Bool("confirm") {
		return nil
	}
	price := "see https://app.hostwolf.net/pricing"
	product := *cl.Product
	product.Prefix = "/api/hostwolf"
	public := *cl
	public.Product, public.MaxRetries = &product, 0
	if d, err := public.Get("/catalog", nil); err == nil {
		if usd, ok := num(field(d, "addons"), "custom_domain_month"); ok && usd > 0 {
			price = "$" + strconv.FormatFloat(usd, 'f', -1, 64) + " per domain a month, billed by the hour"
		}
	}
	return needConfirm(c, what+" ("+price+"; example.com and www.example.com count as two domains; --no-edge or 'edge … off' costs nothing)")
}

func addCustomDomain(c *Ctx) error {
	cl, a, err := customDomainApp(c)
	if err != nil {
		return err
	}
	host := domainHost(c.Arg(1))
	if host == "" {
		return usagef("name a domain, e.g. www.example.com")
	}
	if !c.Bool("no-edge") {
		if err := needEdgeConfirm(c, cl, "add "+host+" on the Hostwolf edge"); err != nil {
			return err
		}
	}
	d, err := cl.Send("POST", customDomainsPath(a), map[string]any{"domain": host, "edge": !c.Bool("no-edge")})
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 404 && customDomainsMissing(cl, a) {
			return changeDomains(c, true)
		}
		if errors.As(err, &ae) && ae.Status == 409 {
			// Held by another account that has not proven it owns the name: the answer carries the TXT that takes it over.
			if r := verificationRecord(map[string]any{"verification_record": field(ae.Body, "verification_record")}); r != nil {
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s is already used by another account that has not proven it owns it.\nIf %s is yours, add this TXT record at your DNS provider:\n  Type:  %s\n  Name:  %s\n  Value: %s\nThen run this command again.", host, host, firstNonEmpty(str(r, "type"), "TXT"), str(r, "name"), str(r, "value"))}
			}
		}
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	if boolean(d, "edge") {
		c.Printf("Added %s to %s through the Hostwolf edge. Add these DNS records at your DNS provider:\n\n", host, str(a, "name"))
	} else {
		c.Printf("Added %s to %s, served directly from the server. Add these DNS records at your DNS provider:\n\n", host, str(a, "name"))
	}
	printDNSRecords(c, d)
	if r := verificationRecord(d); r != nil {
		printVerification(c, a, host, r, boolean(d, "edge"))
	}
	if boolean(d, "restart_required") {
		c.Printf("\nDeploy or restart %s to apply: hostwolf apps restart %s\n", str(a, "name"), str(a, "name"))
	}
	c.Printf("\nCheck progress: hostwolf apps domains check %s %s\n", str(a, "name"), host)
	return nil
}

func removeCustomDomain(c *Ctx) error {
	cl, a, err := customDomainApp(c)
	if err != nil {
		return err
	}
	host := domainHost(c.Arg(1))
	if err := needConfirm(c, fmt.Sprintf("remove domain %s from %s", host, str(a, "name"))); err != nil {
		return err
	}
	d, err := cl.Send("DELETE", customDomainsPath(a)+"/"+pe(host), nil)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 404 && customDomainsMissing(cl, a) {
			return changeDomains(c, false)
		}
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Removed %s from %s.\n", host, str(a, "name"))
	return nil
}

func customDomainStatus(c *Ctx) error { return customDomainStatusRefresh(c, c.Bool("refresh")) }

func customDomainStatusRefresh(c *Ctx, refresh bool) error {
	cl, a, err := customDomainApp(c)
	if err != nil {
		return err
	}
	q := url.Values{}
	if refresh {
		q.Set("refresh", "1")
	}
	if c.Arg(1) == "" {
		pq, paged, err := pageQuery(c)
		if err != nil {
			return err
		}
		var rowsAny []any
		if paged {
			for k, v := range pq {
				q[k] = v
			}
			d, err := cl.Get(customDomainsPath(a), q)
			if err != nil {
				return err
			}
			rowsAny = list(d)
		} else if rowsAny, err = getAllPages(cl, customDomainsPath(a), q); err != nil {
			return err
		}
		if c.JSON {
			return printJSON(c, map[string]any{"data": rowsAny})
		}
		var rows [][]string
		for _, x := range rowsAny {
			rows = append(rows, domainRow(x))
		}
		if len(rows) == 0 {
			c.Info("%s has no domains.", str(a, "name"))
			return nil
		}
		table(c, []string{"DOMAIN", "EDGE", "STATUS", "ROUTING", "TLS"}, rows)
		for _, x := range rowsAny {
			if r := verificationRecord(x); r != nil {
				c.Printf("\n%s is waiting for its ownership record.\n", str(x, "domain"))
				printVerification(c, a, str(x, "domain"), r, boolean(x, "edge"))
			}
		}
		return nil
	}
	d, err := cl.Get(customDomainsPath(a)+"/"+pe(domainHost(c.Arg(1))), q)
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	table(c, []string{"DOMAIN", "EDGE", "STATUS", "ROUTING", "TLS"}, [][]string{domainRow(d)})
	if e := str(d, "error"); e != "" {
		c.Printf("\nError: %s\n", e)
	}
	c.Println()
	printDNSRecords(c, d)
	if r := verificationRecord(d); r != nil {
		printVerification(c, a, str(d, "domain"), r, boolean(d, "edge"))
	}
	return nil
}

// verificationRecord is the TXT record a domain still needs (nil once it is verified).
func verificationRecord(d any) map[string]any {
	if v, ok := field(d, "verified").(bool); ok && v {
		return nil
	}
	r, _ := field(d, "verification_record").(map[string]any)
	if str(r, "name") == "" || str(r, "value") == "" {
		return nil
	}
	return r
}

// printVerification says exactly which TXT record proves ownership and what to run afterwards.
func printVerification(c *Ctx, a any, host string, r map[string]any, edge bool) {
	c.Printf("\nAdd this TXT record at your DNS provider to prove you own %s:\n  Type:  %s\n  Name:  %s\n  Value: %s\n", host, firstNonEmpty(str(r, "type"), "TXT"), str(r, "name"), str(r, "value"))
	if edge {
		c.Println("The domain does not go live until this record is found. An unverified domain is released after 7 days.")
	} else {
		c.Println("A domain served directly keeps working without it, but the record stops another account from claiming the name.")
	}
	c.Printf("When it is added, run: hostwolf apps domains check %s %s\n", str(a, "name"), host)
}

func domainRow(x any) []string {
	edge := "off"
	if boolean(x, "edge") {
		edge = "on"
	}
	routing := str(x, "routing")
	if routing == "nearest_city" {
		routing = "nearest city"
	}
	return []string{str(x, "domain"), edge, strings.ReplaceAll(str(x, "status"), "_", " "), routing, str(x, "tls")}
}

func purgeCustomDomain(c *Ctx) error {
	cl, a, err := customDomainApp(c)
	if err != nil {
		return err
	}
	host := domainHost(c.Arg(1))
	cl.MaxRetries = 0 // a 429 here is the once-a-minute limit, not a reason to wait and retry
	d, err := cl.Send("POST", customDomainsPath(a)+"/"+pe(host)+"/purge-cache", map[string]any{})
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 429 {
			return &ExitError{Code: exitError, Msg: "The cache can be purged once a minute per domain. Try again shortly."}
		}
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Purged the edge cache of %s.\n", host)
	return nil
}

func setCustomDomainEdge(c *Ctx) error {
	var on bool
	switch strings.ToLower(c.Arg(2)) {
	case "on":
		on = true
	case "off":
		on = false
	default:
		return usagef("say on or off, not %q", c.Arg(2))
	}
	cl, a, err := customDomainApp(c)
	if err != nil {
		return err
	}
	host := domainHost(c.Arg(1))
	if on {
		if err := needEdgeConfirm(c, cl, "turn the Hostwolf edge on for "+host); err != nil {
			return err
		}
	}
	d, err := cl.Send("PATCH", customDomainsPath(a)+"/"+pe(host), map[string]any{"edge": on})
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, d)
	}
	if on {
		c.Printf("%s now goes through the Hostwolf edge. Point its DNS at these records:\n\n", host)
	} else {
		c.Printf("%s is now served directly from the server (no edge caching or protection). Point its DNS at these records:\n\n", host)
	}
	printDNSRecords(c, d)
	return nil
}

// ---- autoscaling --------------------------------------------------------------------

func appsAutoscalingCmd() *Command {
	return &Command{
		Name: "autoscaling", Aliases: []string{"scale", "autoscale"}, Short: "An app or worker's autoscaling policy and signals", Default: "get",
		Sub: []*Command{
			appsScaleSignalCmd(),
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show the policy, live copies and this month's autoscaled spend", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) { f.String("worker", "", "Worker name or uuid (omit for web app)") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					a, err := resolveScalingApp(c, cl)
					if err != nil {
						return err
					}
					d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/autoscaling", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					p := field(d, "policy")
					on := "off"
					if boolean(p, "enabled") {
						on = "on"
					}
					cities := str(p, "allowed_cities")
					if cities == "" {
						cities = "anywhere near your visitors"
					}
					// Shown only when the API sends the field (an older console doesn't).
					fallback := ""
					if _, ok := field(p, "region_fallback").(bool); ok {
						fallback = "off"
						if boolean(p, "region_fallback") {
							fallback = "on"
						}
					}
					// Shown only when the API sends the field: where the fallback may add the server instead.
					scope := ""
					if _, ok := field(p, "region_fallback_scope").(string); ok {
						scope = "any region (the closest one)"
						if str(p, "region_fallback_scope") == "continent" {
							scope = "own continent only"
						}
					}
					kv(c, "Autoscaling", on, "Copies", str(p, "min_copies")+" to "+str(p, "max_copies"), "Monthly cap", money(p, "monthly_cap_usd"),
						"Cities", cities, "Region fallback", fallback, "Fallback scope", scope, "Scale up at", str(p, "scale_up_cpu")+"% CPU for "+str(p, "scale_up_minutes")+" min",
						"Scale down at", str(p, "scale_down_cpu")+"% CPU for "+str(p, "scale_down_minutes")+" min", "Cooldown", str(p, "cooldown_minutes")+" min",
						"Can't turn on", str(d, "blocker"), "Triggers", str(p, "triggers"),
						"Decision", str(field(d, "status"), "decision"), "Reason", str(field(d, "status"), "reason"), "Scale blocked", scaleBlockedText(d))
					if copies := list(field(d, "copies")); len(copies) > 0 {
						c.Println()
						var rows [][]string
						for _, x := range copies {
							kind := "primary"
							if boolean(x, "autoscaled") {
								kind = "autoscaled"
							}
							rows = append(rows, []string{str(x, "hostname"), cityText(x), kind, str(x, "state"), str(x, "cpu")})
						}
						table(c, []string{"COPY", "CITY", "KIND", "STATE", "CPU%"}, rows)
					}
					return nil
				},
			},
			{
				Name: "set", Short: "Change the policy (turning it on or raising the cap needs --confirm)", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Long: `Fields you leave out keep their value. Autoscaled copies are billed per started hour at
the regular server price, up to the monthly cap, so turning autoscaling on or
raising the cap shows the cap and needs --confirm.`,
				Examples: []string{"hostwolf apps autoscaling set my-app --enable --min 1 --max 3 --cap 50 --confirm", "hostwolf apps autoscaling set my-app --disable"},
				Flags: func(f *flagSet) {
					scalingTriggerFlags(f)
					f.String("worker", "", "Worker name or uuid (omit for web app)")
					f.Bool("enable", false, "Turn autoscaling on")
					f.Bool("disable", false, "Turn autoscaling off")
					f.Int("min", 0, "Copies that always run (1-100)")
					f.Int("max", 0, "Most copies (1-100)")
					f.Float64("cap", 0, "Monthly spending cap for autoscaled hours, in USD")
					f.String("cities", "", "Comma-separated city keys where copies may run ('' = anywhere); see 'hostwolf apps servers regions'")
					f.Bool("region-fallback", false, "When the region is sold out, scale into the closest region with the same server type (never at a higher price than your own region's)")
					f.Bool("no-region-fallback", false, "Stop scaling when the region is sold out, instead of using another region")
					f.String("region-fallback-scope", "", "Where the fallback may add the server instead: any (the closest region) or continent (only regions on your own continent)")
					f.Int("scale-up-cpu", 0, "Add a copy above this CPU %")
					f.Int("scale-up-minutes", 0, "…for this many minutes")
					f.Int("scale-down-cpu", 0, "Remove a copy below this CPU %")
					f.Int("scale-down-minutes", 0, "…for this many minutes")
					f.Int("cooldown", 0, "Minutes between changes")
					confirmFlag(f, "Accept autoscaled hours being billed up to the cap")
				},
				Run: func(c *Ctx) error {
					if c.Bool("enable") && c.Bool("disable") {
						return usagef("use --enable or --disable, not both")
					}
					body := map[string]any{}
					if c.Bool("enable") {
						body["enabled"] = true
					}
					if c.Bool("disable") {
						body["enabled"] = false
					}
					for flagName, key := range map[string]string{"min": "min_copies", "max": "max_copies", "scale-up-cpu": "scale_up_cpu", "scale-up-minutes": "scale_up_minutes",
						"scale-down-cpu": "scale_down_cpu", "scale-down-minutes": "scale_down_minutes", "cooldown": "cooldown_minutes"} {
						if c.IsSet(flagName) {
							body[key] = c.Int(flagName)
						}
					}
					if c.IsSet("cap") {
						body["monthly_cap_usd"] = c.Float("cap")
					}
					if c.IsSet("cities") {
						cities := []string{}
						for _, x := range strings.Split(c.String("cities"), ",") {
							if x = strings.TrimSpace(x); x != "" {
								cities = append(cities, x)
							}
						}
						body["allowed_cities"] = cities
					}
					if c.Bool("region-fallback") && c.Bool("no-region-fallback") {
						return usagef("use --region-fallback or --no-region-fallback, not both")
					}
					if c.Bool("region-fallback") {
						body["region_fallback"] = true
					}
					if c.Bool("no-region-fallback") {
						body["region_fallback"] = false
					}
					if scope := strings.TrimSpace(c.String("region-fallback-scope")); scope != "" {
						if scope != "any" && scope != "continent" {
							return usagef("--region-fallback-scope must be any or continent")
						}
						body["region_fallback_scope"] = scope
					}
					if err := scalingTriggerBody(c, body); err != nil {
						return err
					}
					if len(body) == 0 {
						return usagef("nothing to change: pass --enable, --disable, --min, --max, --cap, --cities …")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					a, err := resolveScalingApp(c, cl)
					if err != nil {
						return err
					}
					path := "/applications/" + pe(str(a, "uuid")) + "/autoscaling"
					cur, err := cl.Get(path, nil)
					if err != nil {
						return err
					}
					p := field(cur, "policy")
					willBeOn := boolean(p, "enabled")
					if v, ok := body["enabled"].(bool); ok {
						willBeOn = v
					}
					curCap, _ := num(p, "monthly_cap_usd")
					newCap := curCap
					if v, ok := body["monthly_cap_usd"].(float64); ok {
						newCap = v
					}
					raises := willBeOn && (!boolean(p, "enabled") || newCap > curCap)
					if raises && !c.Bool("confirm") {
						return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: with autoscaling on, extra copies are billed per started hour at the regular server price, up to $%.2f a month.\nRun the same command again with --confirm to go ahead.", newCap)}
					}
					d, err := cl.Do(Req{Method: "PUT", Path: path, Body: body, Idempotent: true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d.Data)
					}
					c.Printf("%s\n", firstNonEmpty(str(d.Data, "message"), "Autoscaling policy saved."))
					return nil
				},
			},
		},
	}
}

// ---- spend --------------------------------------------------------------------------

func appsSpendCmd() *Command {
	return &Command{
		Name: "spend", Short: "This month's estimated spend: servers and usage", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/billing/usage", nil)
			if err != nil {
				return err
			}
			credit := teamCredit(cl)
			if c.JSON {
				if m, ok := d.(map[string]any); ok && credit != nil {
					m["account_credit"] = credit
				}
				return printJSON(c, d)
			}
			printCredit(c, credit)
			c.Printf("%s so far in %s (estimate until the invoice is issued)\n\n", money(d, "total_this_month_usd"), str(d, "month"))
			var rows [][]string
			for _, s := range list(field(d, "servers")) {
				note := ""
				if boolean(s, "cancel_at_period_end") {
					note = "cancels at period end"
				} else if boolean(s, "resized_this_month") {
					note = "resized this month"
				}
				label := str(s, "label")
				if label == "" || label == str(s, "uuid") {
					label = str(s, "kind") + " server" // an older console named database servers by their uuid
				}
				if boolean(s, "deleted") || str(s, "status") == "deleted" {
					label += " (deleted)"
				}
				rows = append(rows, []string{label, str(s, "kind"), str(s, "size"), money(s, "monthly_price") + "/mo", money(s, "this_month_usd"), note})
			}
			if len(rows) > 0 {
				table(c, []string{"SERVER", "KIND", "SIZE", "PLAN", "THIS MONTH", ""}, rows)
				c.Println()
			}
			rows = nil
			for _, u := range list(field(d, "usage")) {
				rows = append(rows, []string{str(u, "description"), money(u, "this_month_usd")})
				for _, it := range list(field(u, "items")) {
					rows = append(rows, []string{"  " + str(it, "label") + " " + str(it, "detail"), money(it, "this_month_usd")})
				}
			}
			if len(rows) > 0 {
				table(c, []string{"USAGE", "THIS MONTH"}, rows)
			}
			return nil
		},
	}
}

// ---- account credit -----------------------------------------------------------------

// dateText is the date part of an API timestamp (2026-11-06T10:00:00Z -> 2026-11-06).
func dateText(ts string) string {
	if len(ts) >= 10 && ts[4] == '-' {
		return ts[:10]
	}
	return ts
}

// teamCredit is the team's account_credit object, or nil for card teams and when it cannot be read
// (older consoles do not send it; spend still works without it).
func teamCredit(cl *Client) any {
	t, err := cl.Get("/team", nil)
	if err != nil {
		return nil
	}
	if cr := field(t, "account_credit"); cr != nil {
		return cr
	}
	return nil
}

// printCredit prints the balance, what is owed and, when the servers were stopped for a lack of
// credit, the notice with the deletion date.
func printCredit(c *Ctx, credit any) {
	if credit == nil {
		return
	}
	c.Printf("Account credit: %s", money(credit, "balance_usd"))
	if o, ok := num(credit, "owed_usd"); ok && o > 0 {
		c.Printf("  (owed: %s, taken from the next credit you add)", money(credit, "owed_usd"))
	}
	c.Println()
	if str(credit, "suspended_at") != "" {
		c.Printf("Servers stopped: account credit ran out")
		if d := dateText(str(credit, "delete_at")); d != "" {
			c.Printf(" - deleted on %s unless credit is added", d)
		} else {
			c.Printf(" - they are deleted unless credit is added")
		}
		c.Println()
	}
	c.Println()
}

// serverDisplayName is a server's name, or for servers without one (database and storage servers) the first label of
// its hostname or private hostname, e.g. "s44d7e0" (the list showed an empty NAME for them; found live 2026-10-19).
func serverDisplayName(s any) string {
	if n := str(s, "name"); n != "" {
		return n
	}
	for _, k := range []string{"hostname", "private_hostname"} {
		if h := str(s, k); h != "" {
			return strings.SplitN(h, ".", 2)[0]
		}
	}
	return "-"
}

// serverKindText is the kind column: a storage server is a database-kind order with purpose "storage" in the API, but
// customers order and see it as a storage server (the list said "database"; found live 2026-10-19).
func serverKindText(s any) string {
	if str(s, "purpose") == "storage" {
		return "storage"
	}
	return str(s, "kind")
}

// confirmBody confirms the upgrade of the quote just shown: when the machine behind
// the quote changed in between, the console refuses and nothing is upgraded.
// resizeRestarts is true when applying the quote restarts the server: the quote says in_place, or says
// nothing (a VPS), unless the customer asked for replace, which never restarts.
func resizeRestarts(quote any, mode string) bool {
	if mode == "replace" {
		return false
	}
	q := str(quote, "mode")
	return q == "in_place" || (q == "" && mode != "replace")
}

func resizeHow(quote any, restarts bool) string {
	switch {
	case restarts:
		return "short restart of the server"
	case str(quote, "mode") == "replace":
		return "your apps stay online (a new server takes over)"
	}
	return ""
}

// resizeError turns the 409/422 answers of a resize into plain instructions. Nothing was changed.
func resizeError(err error, kind string) error {
	var ae *APIError
	if !errors.As(err, &ae) || (ae.Status != 409 && ae.Status != 422 && ae.Status != 503) {
		return err
	}
	why := apiFieldWords(strings.TrimSpace(ae.Message))
	say := func(text string) error {
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + text}
	}
	switch ae.Code {
	case "restart_acknowledgement_required":
		if kind == "vps" {
			return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: this resize restarts the VPS briefly. Run the command again with --acknowledge-restart to accept that."}
		}
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: this resize restarts the server briefly. Run it again with --acknowledge-restart (or --mode in_place) to accept that, or --mode replace to keep your apps online."}
	case "replace_unavailable":
		return say("resizing without a restart is not possible right now: " + why + " Accept a short restart with --mode in_place, or try again later.")
	case "situation_changed":
		return say("the room for a restart-free resize went away after you confirmed. Run the command without --confirm to get a fresh quote. " + why)
	case "downsize_disk_too_full":
		return say("the smaller size does not fit what is stored on the disk. " + why + " Free some space, or choose a larger size.")
	case "downsize_disk_unchecked":
		return say("the used disk space could not be measured just now, so the smaller size is refused. Try again in a moment. " + why)
	case "paused_confirmation_required":
		return say("this database server cannot be copied live; writes would pause during the change. " + why)
	case "unavailable":
		return say("that size is not available at this location right now. " + why)
	case "size_not_in_place":
		return say("this server cannot change to that size; the city sells it on another server. " + why)
	case "autoscaled_copy":
		return say("an automatically added copy follows the main server's size; resize the main server instead. " + why)
	}
	return err
}

// apiFieldWords drops the sentences of an API message that name request fields ("send resize_mode=in_place"): a CLI user passes flags, not fields.
func apiFieldWords(msg string) string {
	var keep []string
	for _, sentence := range strings.SplitAfter(msg, ". ") {
		if regexp.MustCompile(`resize_mode|acknowledge_restart|\bsend [a-z_]+=`).MatchString(sentence) {
			continue
		}
		keep = append(keep, sentence)
	}
	return strings.TrimSpace(strings.Join(keep, ""))
}

func confirmBody(size string, quote any) map[string]any {
	body := map[string]any{"size": size, "confirm": true}
	if id := str(field(quote, "hardware"), "offer_id"); id != "" {
		body["expected_offer_id"] = id
	}
	return body
}
