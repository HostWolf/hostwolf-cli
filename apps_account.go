package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

func yesFlags(f *flagSet, usage string) {
	f.Bool("yes", false, usage)
	f.Bool("confirm", false, "Same as --yes")
}

func agreed(c *Ctx) bool { return c.Bool("yes") || c.Bool("confirm") }

func flagPassed(c *Ctx, name string) bool {
	passed := false
	c.fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			passed = true
		}
	})
	return passed
}

func purchaseError(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == 402 || apiCode(ae) == "insufficient_credit") {
		return &ExitError{Code: exitError, Msg: "Error: account credit does not cover this order" + neededText(ae) + ". Add credit in the console, or pay on the payment page, then run the command again" + keyHint(ae) + "."}
	}
	return orderError(err)
}

func appsServerPurchaseCmd() *Command {
	return &Command{
		Name: "purchase", Short: "Order an app, database or storage server (asks first; --yes to pay)", MaxArgs: 0,
		Long: `Places the order. When account credit covers the first month the server starts.
Otherwise a payment page is printed. A VPS is ordered with 'hostwolf apps vps create'.
A storage server is a database server with --purpose storage and --volume-gb.
Nothing is ordered without --yes.`,
		Examples: []string{
			"hostwolf apps servers purchase --kind app --size s --city nuremberg",
			"hostwolf apps servers purchase --kind app --size s --city nuremberg --yes",
			"hostwolf apps servers purchase --kind database --purpose storage --volume-gb 100 --size m --city frankfurt --yes",
		},
		Flags: func(f *flagSet) {
			f.String("kind", "app", "app or database")
			f.String("size", "s", "Size: s, m, l, xl (shared) or ds, dm, dl, dxl (dedicated); 4/8/16/32 GB RAM")
			f.String("city", "", "City name or city key, e.g. nuremberg (default: the cheapest available)")
			f.String("region", "", "Same as --city")
			f.String("purpose", "", "storage, with --kind database, orders a storage server")
			f.Int("volume-gb", 0, "Storage volume size in GB (required with --purpose storage)")
			f.String("offer", "", "Refuse the order if the machine behind this price has changed")
			f.String("max-price", "", maxPriceHelp)
			f.String("idempotency-key", "", "Reuse a key when retrying so one order is never placed twice")
			yesFlags(f, "Place the order")
			f.Bool("open", false, "Open the payment page in your browser")
		},
		Run: func(c *Ctx) error {
			kind := c.String("kind")
			if kind != "app" && kind != "database" {
				return usagef("--kind must be app or database (a VPS is ordered with: hostwolf apps vps create)")
			}
			size := strings.ToLower(c.String("size"))
			if !validSize(size) {
				return usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
			}
			purpose := c.String("purpose")
			volume := c.Int("volume-gb")
			if purpose != "" && purpose != "storage" {
				return usagef("--purpose must be storage")
			}
			if purpose == "storage" && kind != "database" {
				return usagef("--purpose storage is only for --kind database")
			}
			if purpose == "storage" && volume < 1 {
				return usagef("--volume-gb is required with --purpose storage")
			}
			if purpose == "" && volume != 0 {
				return usagef("--volume-gb is only used with --purpose storage")
			}
			key := c.String("idempotency-key")
			if key == "" {
				key = newUUID()
			} else if !idempotencyKeyRe.MatchString(key) {
				return usagef("--idempotency-key must be 8 to 64 letters, digits or dashes")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/regions", url.Values{"size": {size}, "kind": {"app"}})
			if err != nil {
				return err
			}
			city := firstNonEmpty(c.String("city"), c.String("region"))
			region, err := pickRegion(list(field(d, "regions")), city)
			if err != nil {
				return err
			}
			regionKey := firstNonEmpty(cityKeyOf(str(region, "id"), str(region, "city")), str(region, "id"))
			label := "App server"
			if kind == "database" && purpose == "storage" {
				label = "Storage server"
			} else if kind == "database" {
				label = "Database server"
			}
			if !agreed(c) {
				if c.JSON {
					if err := printJSON(c, map[string]any{"purchased": false, "confirm_required": true, "kind": kind, "size": size, "region": regionKey, "monthly_price": field(region, "monthly_price"), "currency": "USD"}); err != nil {
						return err
					}
				} else {
					extra := ""
					if purpose == "storage" {
						extra = fmt.Sprintf(" for the server; the %d GB volume is billed on top of that price (see https://app.hostwolf.net/pricing), and --max-price covers the server only", volume)
					}
					c.Printf("%s, size %s%s in %s: %s a month%s.\n", label, strings.ToUpper(size), hardwareParen(field(region, "hardware")), str(region, "city"), money(region, "monthly_price"), extra)
					c.Printf("Nothing was ordered. Run the same command with --yes to order it.\n")
				}
				return &ExitError{Code: exitConfirm, Msg: "Not ordered. Run the same command with --yes to order it."}
			}
			body := map[string]any{"kind": kind, "size": size, "region": regionKey}
			if purpose == "storage" {
				body["purpose"] = "storage"
				body["volume_gb"] = volume
			}
			if offer := c.String("offer"); offer != "" {
				body["expected_offer_id"] = offer
			}
			if err := applyMaxPrice(c, body); err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return purchaseError(retryKeyError(err, key))
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			if u := str(r.Data, "checkout_url"); u != "" {
				c.Printf("Pay here to start it:\n")
				openOrPrint(c, u)
				return nil
			}
			c.Printf("The server is being created. The first month is covered by account credit.\n")
			for _, s := range list(field(r.Data, "servers")) {
				c.Printf("%s  %s\n", str(s, "uuid"), firstNonEmpty(str(s, "status"), "creating"))
			}
			return nil
		},
	}
}

func hardwareParen(h any) string {
	if specs := hardwareText(h); specs != "" {
		return " (" + specs + ")"
	}
	return ""
}

func appsServerCheckoutCmd() *Command {
	return &Command{
		Name: "checkout", Short: "Resume an unpaid order (asks first; --yes to go ahead)", Args: "<server>", MinArgs: 1, MaxArgs: 1,
		Long: `For an order whose payment page was left open. When account credit covers the
first month the server starts. Otherwise the payment page is printed again.`,
		Examples: []string{"hostwolf apps servers checkout my-server", "hostwolf apps servers checkout my-server --yes --open"},
		Flags: func(f *flagSet) {
			yesFlags(f, "Resume the order")
			f.Bool("open", false, "Open the payment page in your browser")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			s, err := resolvePurchased(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not resumed. Run the same command with --yes to resume the order. It may start the server from account credit or open a payment page."}
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(s, "uuid")) + "/checkout", Idempotent: true})
			if err != nil {
				return purchaseError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			if u := str(r.Data, "checkout_url"); u != "" {
				c.Printf("Pay here to start it:\n")
				openOrPrint(c, u)
				return nil
			}
			c.Printf("The server is being created. The first month is covered by account credit.\n")
			return nil
		},
	}
}

func appsServerUpdateCmd() *Command {
	return &Command{
		Name: "update", Aliases: []string{"rename"}, Short: "Rename an app server or change its deployment limits", Args: "<server>", MinArgs: 1, MaxArgs: 1,
		Long: `Changes the name, description or deployment limits on the app server record.
A VPS has no app server record. Pass at least one flag.`,
		Examples: []string{
			"hostwolf apps servers update my-server --name web",
			"hostwolf apps servers update my-server --description \"production web\"",
		},
		Flags: func(f *flagSet) {
			f.String("name", "", "New name")
			f.String("description", "", "New description")
			f.Int("deploy-timeout", 0, "Deployment timeout in seconds")
			f.Int("concurrent-builds", 0, "How many builds may run at once")
			f.Int("queue-limit", 0, "How many deployments may wait")
		},
		Run: func(c *Ctx) error {
			body := map[string]any{}
			if flagPassed(c, "name") {
				body["name"] = c.String("name")
			}
			if flagPassed(c, "description") {
				body["description"] = c.String("description")
			}
			for _, pair := range []struct{ flag, field string }{
				{"deploy-timeout", "dynamic_timeout"},
				{"concurrent-builds", "concurrent_builds"},
				{"queue-limit", "deployment_queue_limit"},
			} {
				if !flagPassed(c, pair.flag) {
					continue
				}
				n := c.Int(pair.flag)
				if n < 1 {
					return usagef("--%s must be at least 1", pair.flag)
				}
				body[pair.field] = n
			}
			if len(body) == 0 {
				return usagef("pass --name, --description, --deploy-timeout, --concurrent-builds or --queue-limit")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			s, err := resolvePurchased(cl, c.Arg(0))
			if err != nil {
				return err
			}
			id := str(s, "server_uuid")
			if id == "" {
				return usagef("this server has no app server record to update")
			}
			r, err := cl.Do(Req{Method: "PATCH", Path: "/servers/" + pe(id), Body: body})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Updated %s.\n", firstNonEmpty(str(r.Data, "name"), serverDisplayName(s)))
			return nil
		},
	}
}

func appsBillingCmd() *Command {
	return &Command{
		Name: "billing", Short: "Account credit, spending alerts and the billing page",
		Long: `Credit is the balance and its ledger. Alerts email you about this month's spend.
The billing page lists invoices and payment methods. Estimated spend for the month
is 'hostwolf apps spend'.`,
		Sub: []*Command{appsBillingCreditCmd(), appsBillingBalanceCmd(), appsBillingTopUpCmd(), appsBillingInvoicesCmd(), appsBillingEventsCmd(), appsBillingAlertsCmd(), appsBillingAutoRechargeCmd(), appsBillingPortalCmd(), appsBillingCardCmd(), appsBillingSummaryCmd()},
	}
}

func appsBillingCreditCmd() *Command {
	return &Command{
		Name: "credit", Short: "Account credit balance and ledger", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.Int("page", 1, "Ledger page")
			f.Int("per-page", 15, "Ledger rows per page (1-100)")
		},
		Run: func(c *Ctx) error {
			per := c.Int("per-page")
			if per < 1 || per > 100 {
				return usagef("--per-page must be from 1 to 100")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{"per_page": {strconv.Itoa(per)}}
			if p := c.Int("page"); p > 1 {
				q.Set("page", strconv.Itoa(p))
			}
			d, err := cl.Get("/hostwolf/billing/credit", q)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Balance %s", money(d, "balance_usd"))
			if owed, ok := num(d, "owed_usd"); ok && owed > 0 {
				c.Printf("  owed %s", money(d, "owed_usd"))
			}
			c.Printf("\nUsed this month %s   added %s   used in total %s\n", money(d, "used_month_usd"), money(d, "added_total_usd"), money(d, "used_total_usd"))
			if sus := field(d, "suspended"); sus != nil {
				c.Printf("Stopped since %s. Servers are deleted at %s unless credit is added.\n", dateText(str(sus, "since")), dateText(str(sus, "delete_at")))
			}
			var rows [][]string
			for _, e := range list(field(d, "entries")) {
				rows = append(rows, []string{dateText(str(e, "at")), str(e, "description"), money(e, "amount_usd"), money(e, "balance_usd")})
			}
			if len(rows) > 0 {
				c.Println()
				table(c, []string{"DATE", "ENTRY", "AMOUNT", "BALANCE"}, rows)
			}
			return nil
		},
	}
}

func appsBillingTopUpCmd() *Command {
	return &Command{
		Name: "top-up", Short: "Create a checkout link to add credit", MaxArgs: 0,
		Long: "Creates a checkout link; open it to pay by card. Credit appears on the ledger after payment.",
		Flags: func(f *flagSet) {
			f.String("amount", "", "Amount in dollars (5-1000)")
			yesFlags(f, "Create checkout link")
		},
		Run: func(c *Ctx) error {
			if !flagPassed(c, "amount") {
				return usagef("pass --amount")
			}
			amount, err := dollarsToCents(c.String("amount"))
			if err != nil {
				return err
			}
			if amount < 500 || amount > 100000 {
				return usagef("--amount must be from 5 to 1000 dollars")
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not created. Run the same command with --yes to create the checkout link. Nothing is charged until you pay on that page."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/billing/top-up", map[string]any{"amount_cents": amount})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Open this URL to pay by card: %s\n", str(d, "url"))
			return nil
		},
	}
}

func appsBillingInvoicesCmd() *Command {
	return &Command{
		Name: "invoices", Short: "List invoices and credit top-ups", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.Int("limit", 20, "Invoices per page (1-100)")
			f.String("after", "", "Invoice ID to start after")
		},
		Run: func(c *Ctx) error {
			limit := c.Int("limit")
			if limit < 1 || limit > 100 {
				return usagef("--limit must be from 1 to 100")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{"limit": {strconv.Itoa(limit)}}
			if after := c.String("after"); after != "" {
				q.Set("starting_after", after)
			}
			d, err := cl.Get("/hostwolf/billing/invoices", q)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, invoice := range list(field(d, "invoices")) {
				rows = append(rows, []string{str(invoice, "id"), str(invoice, "number"), dateText(str(invoice, "created_at")), str(invoice, "status"), str(invoice, "kind"), money(invoice, "amount_usd")})
			}
			table(c, []string{"ID", "NUMBER", "DATE", "STATUS", "KIND", "AMOUNT"}, rows)
			if cursor := str(d, "next_cursor"); cursor != "" {
				c.Printf("Next page: --after %s\n", cursor)
			}
			return nil
		},
	}
}

func appsBillingEventsCmd() *Command {
	return &Command{
		Name: "events", Short: "Price-change events of your team (announced, withdrawn, applied)", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.Int("limit", 50, "Events per page (1-500)")
			f.String("after", "", "Event ID to start after")
			f.String("types", "", "Only these types: price.notice, price.notice_withdrawn, price.applied (comma-separated)")
		},
		Run: func(c *Ctx) error {
			limit := c.Int("limit")
			if limit < 1 || limit > 500 {
				return usagef("--limit must be from 1 to 500")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{"limit": {strconv.Itoa(limit)}}
			if after := c.String("after"); after != "" {
				q.Set("after", after)
			}
			if types := c.String("types"); types != "" {
				q.Set("types", types)
			}
			d, err := cl.Get("/hostwolf/events", q)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			rows := [][]string{}
			for _, e := range list(field(d, "data")) {
				rows = append(rows, []string{str(e, "id"), str(e, "type"), str(e, "data.resource.id"), str(e, "data.old_price"), str(e, "data.new_price"), dateText(str(e, "data.effective_at"))})
			}
			table(c, []string{"ID", "TYPE", "RESOURCE", "OLD", "NEW", "EFFECTIVE"}, rows)
			if cursor := str(d, "next_cursor"); cursor != "" {
				c.Printf("Next page: --after %s\n", cursor)
			}
			return nil
		},
	}
}

func appsBillingAlertsCmd() *Command {
	return &Command{
		Name: "alerts", Short: "Alert when this month's spend passes a threshold or a budget (email, webhook, Discord, Slack, Telegram)", Default: "get",
		Sub: []*Command{
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show spending alerts", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/hostwolf/billing/alerts", nil)
					if err != nil {
						return err
					}
					return printSpendAlerts(c, d)
				},
			},
			{
				Name: "set", Short: "Set spending alerts (asks first; --yes to save)", MaxArgs: 0,
				Long: `Each amount is dollars from 0.50 to 100000, or off. An amount you leave out
is kept. Alerts never stop servers.

--channels picks where alerts go: a comma-separated list of email, webhook, discord, slack
and telegram. Channels other than email must already be set up in the console under
Notifications. Without --channels the selection is kept (email by default).`,
				Examples: []string{"hostwolf apps billing alerts set --threshold 25 --budget 100 --yes", "hostwolf apps billing alerts set --threshold off --yes", "hostwolf apps billing alerts set --channels email,slack --yes"},
				Flags: func(f *flagSet) {
					f.String("threshold", "", "Alert when estimated spend passes this, or off")
					f.String("budget", "", "Also alert at 50, 80 and 100 percent of this, or off")
					f.String("channels", "", "Where alerts go: email, webhook, discord, slack, telegram (comma-separated)")
					yesFlags(f, "Save the alerts")
				},
				Run: func(c *Ctx) error {
					if !flagPassed(c, "threshold") && !flagPassed(c, "budget") && !flagPassed(c, "channels") {
						return usagef("pass --threshold, --budget or --channels (any of them)")
					}
					var channels []string
					if flagPassed(c, "channels") {
						seen := map[string]bool{}
						for _, ch := range strings.Split(c.String("channels"), ",") {
							ch = strings.ToLower(strings.TrimSpace(ch))
							if ch == "" || seen[ch] {
								continue
							}
							if !inList(ch, []string{"email", "webhook", "discord", "slack", "telegram"}) {
								return usagef("--channels takes email, webhook, discord, slack or telegram")
							}
							seen[ch] = true
							channels = append(channels, ch)
						}
						if len(channels) == 0 {
							return usagef("--channels needs at least one of email, webhook, discord, slack, telegram")
						}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					cur, err := cl.Get("/hostwolf/billing/alerts", nil)
					if err != nil {
						return err
					}
					body := map[string]any{
						"threshold_usd": dollarField(cur, "threshold_usd"),
						"budget_usd":    dollarField(cur, "budget_usd"),
					}
					if flagPassed(c, "threshold") {
						v, err := dollarOrOff(c.String("threshold"))
						if err != nil {
							return err
						}
						body["threshold_usd"] = v
					}
					if flagPassed(c, "budget") {
						v, err := dollarOrOff(c.String("budget"))
						if err != nil {
							return err
						}
						body["budget_usd"] = v
					}
					if channels != nil {
						body["channels"] = channels
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not saved. Run the same command with --yes to save the spending alerts."}
					}
					d, err := cl.Send("PUT", "/hostwolf/billing/alerts", body)
					if err != nil {
						return err
					}
					return printSpendAlerts(c, d)
				},
			},
		},
	}
}

func dollarField(v any, name string) any {
	raw := field(v, name)
	if raw == nil {
		return nil
	}
	switch n := raw.(type) {
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case json.Number:
		return n.String()
	case string:
		return n
	}
	return nil
}

func dollarOrOff(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "off" || s == "none" {
		return nil, nil
	}
	if !dollarRe.MatchString(s) {
		return nil, usagef("an amount is dollars, like 25 or 25.00, or off")
	}
	n, _ := strconv.ParseFloat(s, 64)
	if n < 0.5 || n > 100000 {
		return nil, usagef("an alert amount is from 0.50 to 100000, or off")
	}
	return s, nil
}

var dollarRe = regexp.MustCompile(`^\d+(\.\d{1,2})?$`)

func printSpendAlerts(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Month %s\n", str(d, "month"))
	c.Printf("Threshold %s\n", alertAmount(field(d, "threshold_usd")))
	c.Printf("Budget %s\n", alertAmount(field(d, "budget_usd")))
	if chans := list(field(d, "channels")); len(chans) > 0 {
		var names []string
		for _, ch := range chans {
			if s, ok := ch.(string); ok {
				names = append(names, s)
			}
		}
		c.Printf("Sent to %s\n", strings.Join(names, ", "))
	}
	for _, s := range list(field(d, "sent")) {
		c.Printf("Emailed %s at %s (%s)\n", str(s, "level"), money(s, "amount_usd"), dateText(str(s, "emailed_at")))
	}
	return nil
}

func alertAmount(v any) string {
	if v == nil {
		return "off"
	}
	switch n := v.(type) {
	case float64:
		return "$" + strconv.FormatFloat(n, 'f', -1, 64)
	case json.Number:
		return "$" + n.String()
	case string:
		if n == "" {
			return "off"
		}
		return "$" + n
	default:
		return "off"
	}
}

func appsBillingAutoRechargeCmd() *Command {
	return &Command{
		Name: "auto-recharge", Short: "Email a one-click payment link when the balance falls under a threshold", Default: "get",
		Long: `When the balance falls under the threshold the team admins get an email with a payment link for the amount.
The link opens a hosted payment page (the payment provider is the merchant of record and adds tax where it applies) where you confirm the payment.
Nothing is charged until the link is paid. Amounts are dollars here. The API stores cents. The card number is never sent.
A saved card is not needed: turning it on works without one, because the payment page takes any method. Saving a card is optional.`,
		Sub: []*Command{appsBillingAutoRechargeGetCmd(), appsBillingAutoRechargeSetCmd()},
	}
}

func appsBillingAutoRechargeGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show auto-recharge settings", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/billing/auto-recharge", nil)
			if err != nil {
				return err
			}
			return printAutoRecharge(c, d)
		},
	}
}

func appsBillingAutoRechargeSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Set auto-recharge (asks first; --yes to save)", MaxArgs: 0,
		Long: `Threshold and amount are dollars. --cap is a dollar limit for the month, or none.
A cap you leave out is kept. Nothing is charged until the balance falls below the threshold.`,
		Examples: []string{"hostwolf apps billing auto-recharge set --enabled true --threshold 5 --amount 20 --cap 100 --yes", "hostwolf apps billing auto-recharge set --enabled false --threshold 5 --amount 20 --cap none --yes"},
		Flags: func(f *flagSet) {
			f.String("enabled", "", "true or false")
			f.String("threshold", "", "Email the payment link when the balance falls under this many dollars")
			f.String("amount", "", "Dollars in each payment link")
			f.String("cap", "", "Most dollars of payment links paid in a month, or none")
			yesFlags(f, "Save auto-recharge")
		},
		Run: func(c *Ctx) error {
			if !flagPassed(c, "enabled") || !flagPassed(c, "threshold") || !flagPassed(c, "amount") {
				return usagef("pass --enabled, --threshold and --amount")
			}
			on, ok := parseOnOff(c.String("enabled"))
			if !ok {
				return usagef("--enabled must be true or false")
			}
			threshold, err := dollarsToCents(c.String("threshold"))
			if err != nil {
				return err
			}
			amount, err := dollarsToCents(c.String("amount"))
			if err != nil {
				return err
			}
			if threshold < 1 || amount < 1 {
				return usagef("--threshold and --amount must be more than 0")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			var cap any
			if flagPassed(c, "cap") {
				if strings.EqualFold(strings.TrimSpace(c.String("cap")), "none") {
					cap = nil
				} else {
					n, err := dollarsToCents(c.String("cap"))
					if err != nil {
						return err
					}
					if n < 1 {
						return usagef("--cap must be more than 0, or none")
					}
					cap = n
				}
			} else {
				cur, err := cl.Get("/hostwolf/billing/auto-recharge", nil)
				if err != nil {
					return err
				}
				if n, ok := num(cur, "monthly_cap_cents"); ok {
					cap = int(n)
				}
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not saved. Run the same command with --yes to save auto-recharge."}
			}
			body := map[string]any{"enabled": on, "threshold_cents": threshold, "amount_cents": amount, "monthly_cap_cents": cap}
			d, err := cl.Send("PUT", "/hostwolf/billing/auto-recharge", body)
			if err != nil {
				return err
			}
			return printAutoRecharge(c, d)
		},
	}
}

func dollarsToCents(s string) (int, error) {
	s = strings.TrimSpace(strings.TrimPrefix(s, "$"))
	if !dollarRe.MatchString(s) {
		return 0, usagef("an amount is dollars, like 5 or 5.00")
	}
	whole, frac, _ := strings.Cut(s, ".")
	dollars, _ := strconv.Atoi(whole)
	cents := 0
	if frac != "" {
		if len(frac) == 1 {
			frac += "0"
		}
		cents, _ = strconv.Atoi(frac)
	}
	return dollars*100 + cents, nil
}

func centsDollars(v any, path string) string {
	n, ok := num(v, path)
	if !ok {
		return "none"
	}
	return fmt.Sprintf("$%.2f", n/100)
}

func printAutoRecharge(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Auto-recharge %s\n", onOff(boolean(d, "enabled")))
	c.Printf("Threshold %s\n", centsDollars(d, "threshold_cents"))
	c.Printf("Amount %s\n", centsDollars(d, "amount_cents"))
	c.Printf("Monthly cap %s\n", centsDollars(d, "monthly_cap_cents"))
	if card := field(d, "card"); card != nil && str(card, "last4") != "" {
		c.Printf("Card %s ending %s\n", str(card, "brand"), str(card, "last4"))
	}
	return nil
}

// saveCardHelp says how a card really gets saved. No command or API call starts that page: the console's Spend page does
// (Livewire saveCard -> a hosted payment page in setup mode). POST /hostwolf/billing/auto-recharge/card (use-card) only picks the
// card the billing account already has from an earlier payment.
const saveCardHelp = "A new card cannot be saved from the command line or the API. It is optional: auto-recharge works without a card. To save one, open the console page \"This month's spend\" (console.hostwolf.net/hostwolf/spend), section Auto-recharge, and press \"Save a card (optional)\": it opens a secure payment page and nothing is charged."

// useCardError: `use-card` answers 422 on the field `card` when the billing account has no card to offer.
func useCardError(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == 422 && len(ae.Fields["card"]) > 0 {
		return &ExitError{Code: exitError, Msg: "Error: " + ae.Fields["card"][0] + "\n" + saveCardHelp}
	}
	return err
}

func appsBillingPortalCmd() *Command {
	return &Command{
		Name: "portal", Short: "Print the page that lists invoices and payment methods", MaxArgs: 0,
		Flags: func(f *flagSet) { f.Bool("open", false, "Open the page in your browser") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/billing/portal", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			openOrPrint(c, str(d, "url"))
			return nil
		},
	}
}

func appsBillingCardCmd() *Command {
	return &Command{
		Name: "use-card", Short: "Use the card already saved on the billing account for auto-recharge", MaxArgs: 0,
		Long: `No card number is sent. Nothing is charged: auto-recharge emails a payment link when the balance falls below
the threshold. It only picks the card the billing account already has from an earlier payment. A new card is saved in the console, on the
"This month's spend" page, section Auto-recharge ("Save a card (optional)"): no command or API call starts that page. Auto-recharge works without a card.`,
		Examples: []string{"hostwolf apps billing use-card", "hostwolf apps billing use-card --yes"},
		Flags:    func(f *flagSet) { yesFlags(f, "Use the saved card for auto-recharge") },
		Run: func(c *Ctx) error {
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not changed. Run the same command with --yes to use the saved card for auto-recharge. Nothing is charged: auto-recharge only emails a payment link."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/billing/auto-recharge/card", nil)
			if err != nil {
				return useCardError(err)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Auto-recharge is set up with the card already saved on the billing account. Nothing is charged.\n")
			if card := field(d, "card"); card != nil {
				c.Printf("%s ending %s\n", str(card, "brand"), str(card, "last4"))
			}
			return nil
		},
	}
}

func appsBillingBalanceCmd() *Command {
	return &Command{
		Name: "balance", Short: "Credit balance, what is held back and what is left to use", MaxArgs: 0,
		Long: `The team's credit balance in one small answer: the balance, what is owed, the part
held back from prepayment, what a new order can still use and the auto-recharge
threshold. Use "apps billing credit" for the ledger.`,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/billing/balance", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("Balance %s   available %s   held back %s", money(d, "balance_usd"), money(d, "available_usd"), money(d, "reserved_usd"))
			if owed, ok := num(d, "owed_usd"); ok && owed > 0 {
				c.Printf("   owed %s", money(d, "owed_usd"))
			}
			c.Printf("\n")
			if boolean(d, "suspended") {
				c.Printf("Servers are stopped until credit is added.\n")
			}
			if boolean(d, "auto_recharge.enabled") {
				if _, ok := num(d, "auto_recharge.threshold_usd"); ok {
					c.Printf("Auto-recharge on: a payment link is emailed under %s.\n", money(d, "auto_recharge.threshold_usd"))
				} else {
					c.Printf("Auto-recharge on.\n")
				}
			} else {
				c.Printf("Auto-recharge off.\n")
			}
			return nil
		},
	}
}

func appsBillingSummaryCmd() *Command {
	return &Command{
		Name: "summary", Short: "The plans on the billing account: status, next invoice, each server's plan", MaxArgs: 0,
		Long: `One view of the billing account: the payment status, the next invoice date
and the plan of every server. The answer is cached for 10 minutes server-side.`,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/billing/summary", nil)
			if err != nil {
				return err
			}
			return printBillingSummary(c, d)
		},
	}
}

func printBillingSummary(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Status %s", billingStatusText(d))
	if inv := dateText(str(d, "next_invoice_at")); inv != "" {
		c.Printf("   next invoice %s", inv)
	}
	c.Printf("\n")
	if boolean(d, "degraded") {
		c.Printf("Stripe was unreachable for some plans; a missing date means unknown, not that there is none.\n")
	}
	var rows [][]string
	for _, p := range list(field(d, "plans")) {
		rows = append(rows, []string{firstNonEmpty(str(p, "label"), str(p, "server_uuid")), str(p, "kind"), planSize(p), str(p, "server_uuid")})
	}
	table(c, []string{"LABEL", "KIND", "SIZE", "SERVER"}, rows)
	if boolean(d, "pays_from_credit") {
		c.Printf("\nPays from account credit: balance %s, used this month %s.\n", money(d, "credit.balance_usd"), money(d, "credit.used_month_usd"))
		var usage [][]string
		for _, u := range list(field(d, "usage")) {
			usage = append(usage, []string{firstNonEmpty(str(u, "description"), str(u, "kind")), money(u, "this_month_usd")})
		}
		if len(usage) > 0 {
			c.Printf("\n")
			table(c, []string{"USAGE THIS MONTH", "ESTIMATED"}, usage)
		}
	}
	return nil
}

// billingStatusText words the payment status. While degraded, "none" may only
// mean Stripe was unreachable, so it never claims there is no plan.
func billingStatusText(d any) string {
	switch str(d, "status") {
	case "active":
		return "active"
	case "trialing":
		return "trialing"
	case "past_due":
		return "past due"
	}
	if boolean(d, "degraded") {
		return "unknown or no plan"
	}
	return "no plan"
}

// planSize is a plan's size in the display form, "-" when it has none.
func planSize(p any) string {
	if s := strings.ToUpper(str(p, "size")); s != "" {
		return s
	}
	return "-"
}

var webhookEventNames = map[string]bool{
	"server.created": true, "server.ready": true, "server.failed": true, "server.deleted": true,
	"server.abuse_report": true, "server.abuse_suspended": true, "server.abuse_released": true,
	"server.resized": true, "server.resize_failed": true, "database.maintenance_scheduled": true, "database.storage_grown": true,
	"price.notice": true, "price.notice_withdrawn": true, "price.applied": true,
	"team.credit_low": true, "team.credit_stopped": true, "team.credit_restored": true, "team.credit_deletion_scheduled": true,
	"slice.abuse_suspected": true, "slice.abuse_action": true, "slice.abuse_cleared": true, "team.abuse_review": true,
}

func appsWebhooksCmd() *Command {
	return &Command{
		Name: "webhooks", Aliases: []string{"webhook"}, Short: "Lifecycle webhook for server, abuse and credit events", Default: "get",
		Sub: []*Command{
			appsWebhooksGetCmd(), appsWebhooksSetCmd(), appsWebhooksDeleteCmd(), appsWebhooksTestCmd(), appsWebhooksDeliveriesCmd(), appsWebhooksRedeliverCmd(),
		},
	}
}

func appsWebhooksGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show the lifecycle webhook", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/webhooks", nil)
			if err != nil {
				return err
			}
			return printWebhook(c, d)
		},
	}
}

func printWebhook(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	on := "off"
	if boolean(d, "enabled") {
		on = "on"
	}
	c.Printf("Webhook %s\n", on)
	c.Printf("URL %s\n", firstNonEmpty(str(d, "url"), "(none)"))
	c.Printf("Events %s\n", strings.Join(stringList(field(d, "events")), ", "))
	if str(d, "secret") != "" {
		c.Printf("Signing secret (shown once): %s\n", str(d, "secret"))
	} else if boolean(d, "secret_set") {
		c.Printf("A signing secret is saved. It is not shown again.\n")
	}
	return nil
}

func stringList(v any) []string {
	var out []string
	for _, item := range list(v) {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func appsWebhooksSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Save the lifecycle webhook (asks first; --yes to save)", MaxArgs: 0,
		Long: `Events are server.created, server.ready, server.failed, server.deleted,
server.abuse_report, server.abuse_suspended, server.abuse_released,
team.credit_low, team.credit_stopped, team.credit_restored, team.credit_deletion_scheduled,
slice.abuse_suspected, slice.abuse_action, slice.abuse_cleared and team.abuse_review.
--rotate generates a new signing secret; the previous one stops working.
The secret is printed once.`,
		Examples: []string{"hostwolf apps webhooks set --url https://example.com/hostwolf --event server.ready --yes"},
		Flags: func(f *flagSet) {
			f.String("url", "", "HTTPS URL that receives the events")
			f.Var(new(repeatable), "event", "Event to send (repeat for more than one)")
			f.Bool("disable", false, "Save the webhook turned off")
			f.Bool("rotate", false, "Generate a new signing secret")
			yesFlags(f, "Save the webhook")
		},
		Run: func(c *Ctx) error {
			urlText := strings.TrimSpace(c.String("url"))
			if urlText == "" {
				return usagef("--url is required")
			}
			events := repeated(c, "event")
			if len(events) == 0 {
				return usagef("pass --event at least once")
			}
			for _, e := range events {
				if !webhookEventNames[e] {
					return usagef("--event must be a server, abuse or credit event")
				}
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not saved. Run the same command with --yes to save the webhook."}
			}
			body := map[string]any{"url": urlText, "enabled": !c.Bool("disable"), "events": events}
			if c.Bool("rotate") {
				body["rotate"] = true
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("PUT", "/hostwolf/webhooks", body)
			if err != nil {
				return err
			}
			return printWebhook(c, d)
		},
	}
}

func appsWebhooksDeleteCmd() *Command {
	return &Command{
		Name: "delete", Aliases: []string{"rm", "clear"}, Short: "Turn the lifecycle webhook off and forget its URL", MaxArgs: 0,
		Flags:    func(f *flagSet) { yesFlags(f, "Remove the webhook") },
		Examples: []string{"hostwolf apps webhooks delete --yes"},
		Run: func(c *Ctx) error {
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not removed. Run the same command with --yes to turn the webhook off and forget its URL."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("DELETE", "/hostwolf/webhooks", nil)
			if err != nil {
				return err
			}
			return printWebhook(c, d)
		},
	}
}

func appsWebhooksTestCmd() *Command {
	return &Command{
		Name: "test", Short: "Send a signed test event to the saved URL", MaxArgs: 0,
		Flags:    func(f *flagSet) { yesFlags(f, "Send the test") },
		Examples: []string{"hostwolf apps webhooks test --yes"},
		Run: func(c *Ctx) error {
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not sent. Run the same command with --yes to send a test event."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/webhooks/test", nil)
			if err != nil {
				return err
			}
			return printDelivery(c, d)
		},
	}
}

func appsWebhooksDeliveriesCmd() *Command {
	return &Command{
		Name: "deliveries", Short: "Recent webhook deliveries, newest first", MaxArgs: 0,
		Flags: func(f *flagSet) { f.Int("per-page", 25, "How many to show (1-100)") },
		Run: func(c *Ctx) error {
			per := c.Int("per-page")
			if per < 1 || per > 100 {
				return usagef("--per-page must be from 1 to 100")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/webhooks/deliveries", url.Values{"per_page": {strconv.Itoa(per)}})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, row := range list(field(d, "data")) {
				rows = append(rows, []string{str(row, "id"), str(row, "event"), str(row, "status"), str(row, "response_code"), str(row, "attempts"), dateText(str(row, "created_at"))})
			}
			table(c, []string{"ID", "EVENT", "STATUS", "CODE", "ATTEMPTS", "DATE"}, rows)
			return nil
		},
	}
}

func appsWebhooksRedeliverCmd() *Command {
	return &Command{
		Name: "redeliver", Short: "Send a past delivery again", Args: "<delivery-id>", MinArgs: 1, MaxArgs: 1,
		Flags:    func(f *flagSet) { yesFlags(f, "Send it again") },
		Examples: []string{"hostwolf apps webhooks redeliver del-1 --yes"},
		Run: func(c *Ctx) error {
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not sent. Run the same command with --yes to send this delivery again."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/hostwolf/webhooks/deliveries/"+pe(c.Arg(0))+"/redeliver", nil)
			if err != nil {
				return err
			}
			return printDelivery(c, d)
		},
	}
}

func printDelivery(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("%s  %s  %s  code %s  attempts %s\n", str(d, "id"), str(d, "event"), str(d, "status"), str(d, "response_code"), str(d, "attempts"))
	return nil
}

var productionAlertEvents = []string{
	"app_down", "deploy_failed", "disk", "memory", "cpu", "database", "db_disk", "job_failed", "oom", "server_unreachable", "restarting", "health_check",
}

// vpsAlertEvents are the two VPS alert kinds: on by default, and a save may leave them out.
var vpsAlertEvents = []string{"vps_down", "vps_disk"}

func appsAlertsCmd() *Command {
	return &Command{
		Name: "alerts", Short: "Production alerts: which events email owners and admins",
		Long: `Unavailable when production alerts are turned off for this team.
Spending alerts are 'hostwolf apps billing alerts'.`,
		Sub: []*Command{appsAlertsGetCmd(), appsAlertsSetCmd()},
	}
}

func appsAlertsGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show production alerts", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/alerts", nil)
			if err != nil {
				return err
			}
			return printProductionAlerts(c, d)
		},
	}
}

func appsAlertsSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Replace production alerts (asks first; --yes to save)", MaxArgs: 0,
		Long: `Pass every event as --event kind=on or kind=off, or a JSON file with events,
email, webhook and an optional url. Omit url in the file to keep the saved one.
The webhook URL is required when the webhook is on.

vps_down (a VPS stops reporting) and vps_disk (the root disk of a VPS is nearly
full) are on by default; leave them out of --event to keep their value.
--vps-down-minutes (2 to 60, default 5) is how long a VPS may stay silent
before the alert, --vps-disk-percent (50 to 99, default 90) the disk level that
raises it after three minutes; leave them out to keep the saved levels.

With flags, name every kind: app_down, deploy_failed, disk, memory, cpu,
database, db_disk, job_failed, oom, server_unreachable, restarting and
health_check, each as --event kind=on or kind=off. For example:
hostwolf apps alerts set --email on --webhook off --event app_down=on
--event deploy_failed=on (and so on for every kind) --vps-down-minutes 10 --yes`,
		Examples: []string{"hostwolf apps alerts set --file alerts.json --yes"},
		Flags: func(f *flagSet) {
			f.String("file", "", "JSON file with events, email, webhook and an optional url")
			f.Var(new(repeatable), "event", "kind=on or kind=off (pass every kind)")
			f.String("email", "", "on or off")
			f.String("webhook", "", "on or off")
			f.String("url", "", "HTTPS URL for the alert webhook")
			f.Int("vps-disk-percent", 0, "Alert when the root disk of a VPS stays above this percent for three minutes (50-99; default 90)")
			f.Int("vps-down-minutes", 0, "Alert when the agent of a VPS has not reported for this many minutes (2-60; default 5)")
			yesFlags(f, "Save production alerts")
		},
		Run: func(c *Ctx) error {
			var body map[string]any
			if path := c.String("file"); path != "" {
				if len(repeated(c, "event")) > 0 || flagPassed(c, "email") || flagPassed(c, "webhook") || flagPassed(c, "url") || flagPassed(c, "vps-disk-percent") || flagPassed(c, "vps-down-minutes") {
					return usagef("use --file or the flags, not both")
				}
				b, err := os.ReadFile(path)
				if err != nil {
					return usagef("could not read %s", path)
				}
				if err := json.Unmarshal(b, &body); err != nil || body == nil {
					return usagef("%s is not a JSON object", path)
				}
			} else {
				if c.String("email") == "" || c.String("webhook") == "" {
					return usagef("pass --email and --webhook (on or off), or --file")
				}
				email, ok := parseOnOff(c.String("email"))
				if !ok {
					return usagef("--email must be on or off")
				}
				hook, ok := parseOnOff(c.String("webhook"))
				if !ok {
					return usagef("--webhook must be on or off")
				}
				events, err := productionEventMap(repeated(c, "event"))
				if err != nil {
					return err
				}
				body = map[string]any{"events": events, "email": email, "webhook": hook}
				if flagPassed(c, "url") {
					body["url"] = c.String("url")
				}
				if flagPassed(c, "vps-disk-percent") {
					n := c.Int("vps-disk-percent")
					if n < 50 || n > 99 {
						return usagef("--vps-disk-percent must be from 50 to 99")
					}
					body["vps_disk_percent"] = n
				}
				if flagPassed(c, "vps-down-minutes") {
					n := c.Int("vps-down-minutes")
					if n < 2 || n > 60 {
						return usagef("--vps-down-minutes must be from 2 to 60")
					}
					body["vps_down_minutes"] = n
				}
			}
			if !agreed(c) {
				return &ExitError{Code: exitConfirm, Msg: "Not saved. Run the same command with --yes to save production alerts."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("PUT", "/hostwolf/alerts", body)
			if err != nil {
				return err
			}
			return printProductionAlerts(c, d)
		},
	}
}

func parseOnOff(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "true", "yes", "1":
		return true, true
	case "off", "false", "no", "0":
		return false, true
	default:
		return false, false
	}
}

func productionEventMap(items []string) (map[string]any, error) {
	known := map[string]bool{}
	for _, k := range productionAlertEvents {
		known[k] = true
	}
	for _, k := range vpsAlertEvents {
		known[k] = true
	}
	all := strings.Join(append(append([]string{}, productionAlertEvents...), vpsAlertEvents...), ", ")
	out := map[string]any{}
	for _, item := range items {
		kind, value, ok := strings.Cut(item, "=")
		if !ok || !known[kind] {
			return nil, usagef("--event must be one of %s, as kind=on or kind=off", all)
		}
		on, good := parseOnOff(value)
		if !good {
			return nil, usagef("--event %s must be on or off", kind)
		}
		out[kind] = on
	}
	for _, k := range productionAlertEvents {
		if _, ok := out[k]; !ok {
			return nil, usagef("pass every event: %s (%s are optional)", strings.Join(productionAlertEvents, ", "), strings.Join(vpsAlertEvents, " and "))
		}
	}
	return out, nil
}

func printProductionAlerts(c *Ctx, d any) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Printf("Email %s\n", onOff(boolean(d, "email")))
	c.Printf("Webhook %s\n", onOff(boolean(d, "webhook")))
	if u := str(d, "url"); u != "" {
		c.Printf("URL %s\n", u)
	}
	events, _ := field(d, "events").(map[string]any)
	for _, kind := range productionAlertEvents {
		on := false
		if events != nil {
			on, _ = events[kind].(bool)
		}
		c.Printf("  %s %s\n", kind, onOff(on))
	}
	for _, kind := range vpsAlertEvents {
		if on, ok := events[kind].(bool); ok {
			c.Printf("  %s %s\n", kind, onOff(on))
		}
	}
	if n, ok := num(d, "vps_down_minutes"); ok {
		c.Printf("VPS down alert after %.0f minutes without a report\n", n)
	}
	if n, ok := num(d, "vps_disk_percent"); ok {
		c.Printf("VPS disk alert above %.0f%% for three minutes\n", n)
	}
	return nil
}

func appsAuditCmd() *Command {
	return &Command{
		Name: "audit", Short: "Recent account activity, newest first", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.Int("per-page", 20, "How many to show (1-100)")
			f.String("search", "", "Find events whose text contains this")
		},
		Run: func(c *Ctx) error {
			per := c.Int("per-page")
			if per < 1 || per > 100 {
				return usagef("--per-page must be from 1 to 100")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{"per_page": {strconv.Itoa(per)}}
			if s := c.String("search"); s != "" {
				q.Set("search", s)
			}
			d, err := cl.Get("/audit-events", q)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, row := range list(field(d, "data")) {
				rows = append(rows, []string{dateText(str(row, "created_at")), str(row, "action"), firstNonEmpty(str(row, "actor_name"), str(row, "source")), str(row, "description")})
			}
			table(c, []string{"DATE", "ACTION", "WHO", "WHAT"}, rows)
			return nil
		},
	}
}
