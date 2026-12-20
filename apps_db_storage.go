package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Storage that grows automatically (growable database storage). No price is hard-coded: the catalog's
// growable_storage block is read live, and the quote answers carry the price.

// dbStorageError prints the API's wording for a refused storage change and says nothing was changed.
func dbStorageError(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.Status {
	case 403, 404, 409, 422, 429:
		msg := strings.TrimSpace(ae.Message)
		switch {
		case ae.Code == "growable_not_enabled":
			msg += " Use --storage disk (the default)."
		case ae.Code == "busy":
			msg += " Wait until the database shows ready."
		case ae.Status == 403 && ae.Code == "":
			msg += " This token cannot change things: adding space, changing the limit and moving need a token with the Write permission (quotes work read-only)."
		case ae.Status == 429 && ae.RetryAfter > 0:
			msg += fmt.Sprintf(" Try again in %d s.", ae.RetryAfter)
		}
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + msg}
	}
	return err
}

// cents shows a price the API already rounded to the cent with two decimals (2.6 -> 2.60). Formatting only, no arithmetic.
func cents(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return str(v, path)
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

func growableCatalog(cl *Client) (any, error) {
	d, err := cl.Get("/managed-databases/catalog", nil)
	if err != nil {
		return nil, dbStorageError(err)
	}
	return field(d, "growable_storage"), nil
}

func applyCreateStorage(c *Ctx, cl *Client, body map[string]any) error {
	storage := strings.ToLower(c.String("storage"))
	switch storage {
	case "", "disk":
		if c.IsSet("grow-max-gb") {
			return usagef("--grow-max-gb is only for --storage growable")
		}
		if storage == "disk" {
			body["storage"] = "disk"
		}
		return nil
	case "growable":
	default:
		return usagef("--storage must be disk or growable")
	}
	max := c.Int("grow-max-gb")
	if max < 10 || max > 1000 {
		return usagef("--grow-max-gb is required with --storage growable (10 to 1000)")
	}
	if !c.Bool("confirm") {
		g, err := growableCatalog(cl)
		if err != nil {
			return err
		}
		if g == nil || g == false {
			return &ExitError{Code: exitError, Msg: "Growable storage is not enabled for this account yet. Create the database with --storage disk (the default)."}
		}
		kv(c, "  Storage", fmt.Sprintf("grows automatically from %s GB up to %d GB", str(g, "start_gb"), max),
			"  Billed", fmt.Sprintf("for the GB it has, not the limit: %s %s per GB a month (%s %s a month at the start; read live, see also app.hostwolf.net/pricing)", str(g, "price_per_gb_month"), str(g, "currency"), str(g, "start_monthly_price"), str(g, "currency")))
		return &ExitError{Code: exitConfirm, Msg: "Not done: this would create a database with storage that grows automatically.\nRun the same command again with --confirm to go ahead."}
	}
	body["storage"] = "growable"
	body["grow_max_gb"] = max
	return nil
}

func printDBStorage(c *Ctx, x any) {
	st := field(x, "storage")
	if st == nil {
		return
	}
	if str(st, "mode") != "growable" {
		kv(c, "Storage", "disk ("+str(st, "size_gb")+" GB, fixed to the tier)")
		return
	}
	line := fmt.Sprintf("grows automatically: %s GB now, limit %s GB, %s%% used", str(st, "size_gb"), str(st, "max_gb"), str(st, "used_percent"))
	kv(c, "Storage", line)
	if v, _ := field(st, "at_max").(bool); v {
		c.Println("It has reached its limit and cannot grow by itself any more. When the space is used up, writes fail with \"no space\": add space or raise the limit.")
		c.Println("  hostwolf apps databases add-storage <database> --size-gb N --confirm   |   hostwolf apps databases storage-limit <database> --max-gb N --confirm")
	}
}

func dbStorageSize(c *Ctx) (int, error) {
	n := c.Int("size-gb")
	if n < 11 || n > 1000 {
		return 0, usagef("--size-gb must be above the current size, from 11 to 1000")
	}
	return n, nil
}

func dbStorageQuoteCmd() *Command {
	return &Command{
		Name: "storage-quote", Short: "What more space costs for a database whose storage grows automatically (changes nothing; works with a read-only token)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) { f.Int("size-gb", 0, "The new size in GB, above the current one") },
		Run: func(c *Ctx) error {
			n, err := dbStorageSize(c)
			if err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			x, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			q, err := cl.Send("POST", "/managed-databases/"+pe(str(x, "uuid"))+"/storage-quote", map[string]any{"size_gb": n})
			if err != nil {
				return dbStorageError(err)
			}
			if c.JSON {
				return printJSON(c, q)
			}
			kv(c, "New size", str(q, "size_gb")+" GB", "Monthly price", cents(q, "monthly_price")+" "+firstNonEmpty(str(q, "currency"), "USD"))
			c.Info("A size above the current limit also raises the limit to it. Nothing was changed.")
			return nil
		},
	}
}

func dbAddStorageCmd() *Command {
	return &Command{
		Name: "add-storage", Short: "Add space to growable database storage now (shows the quote; --confirm to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: "Makes storage that grows automatically bigger now (it never gets smaller; the database keeps running). Billing follows the GB it has. A size above the current limit raises the limit to it.",
		Flags: func(f *flagSet) {
			f.Int("size-gb", 0, "The new size in GB, above the current one")
			confirmFlag(f, "Add the space at the quoted price")
			f.String("idempotency-key", "", "Reuse on retries so one change never runs twice")
		},
		Run: func(c *Ctx) error {
			n, err := dbStorageSize(c)
			if err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			x, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			base := "/managed-databases/" + pe(str(x, "uuid"))
			q, err := cl.Send("POST", base+"/storage-quote", map[string]any{"size_gb": n})
			if err != nil {
				return dbStorageError(err)
			}
			if !c.Bool("confirm") {
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "quote": q}); err != nil {
						return err
					}
				} else {
					kv(c, "  Database", str(x, "name"), "  New size", str(q, "size_gb")+" GB", "  Monthly price", cents(q, "monthly_price")+" "+firstNonEmpty(str(q, "currency"), "USD"))
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would add space and bill the larger size.\nRun the same command again with --confirm to go ahead."}
			}
			body := map[string]any{"size_gb": n}
			if v := field(q, "monthly_price"); v != nil {
				body["expected_monthly_price"] = v
			}
			r, err := cl.Do(Req{Method: "POST", Path: base + "/storage", Body: body, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbStorageError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println("Space added.")
			printDBStorage(c, r.Data)
			return nil
		},
	}
}

func dbStorageLimitCmd() *Command {
	return &Command{
		Name: "storage-limit", Short: "Change the limit growable database storage may grow to; needs --confirm", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: "The limit is not billed, only the space the database has. At least its current size, at most 1000 GB.",
		Flags: func(f *flagSet) {
			f.Int("max-gb", 0, "The new limit in GB, 10 to 1000")
			confirmFlag(f, "Change the limit")
			f.String("idempotency-key", "", "Reuse on retries so one change never runs twice")
		},
		Run: func(c *Ctx) error {
			max := c.Int("max-gb")
			if max < 10 || max > 1000 {
				return usagef("--max-gb must be from 10 to 1000")
			}
			if err := needConfirm(c, fmt.Sprintf("change the limit this database's storage may grow to, to %d GB", max)); err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			x, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PATCH", Path: "/managed-databases/" + pe(str(x, "uuid")) + "/storage", Body: map[string]any{"max_gb": max}, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbStorageError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println("Limit changed.")
			printDBStorage(c, r.Data)
			return nil
		},
	}
}
