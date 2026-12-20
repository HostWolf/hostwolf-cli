package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Small and Big file storage (the API of 2026-11-14). No API returns the prices, so none is hard-coded here:
// a number would go stale. The pricing page is the authority.
const pricingNote = "see app.hostwolf.net/pricing (File storage)"

func tierPrice(tier string, sizeGB int) string { return pricingNote }

func tierName(b any) string {
	switch str(b, "tier") {
	case "big":
		return "Big (1 TB included)"
	case "small":
		return "Small, " + str(b, "quota_gb") + " GB"
	}
	return str(b, "tier")
}

func resizeLine(r any) string {
	s := fmt.Sprintf("%s to %s: %s", str(r, "from_tier"), str(r, "to_tier"), str(r, "phase"))
	if v, _ := field(r, "can_rollback").(bool); v {
		s += " (can be undone for 6 hours after the switch)"
	}
	if e := str(r, "error_code"); e != "" {
		s += " (" + e + ")"
	}
	return s
}

// tierError prints the API's customer wording for a refusal and says nothing was changed.
func tierError(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch {
	case ae.Status == http.StatusPaymentRequired, ae.Status == 409, ae.Status == 422, ae.Code == "not_offered":
		msg := strings.TrimSpace(ae.Message)
		if ae.Code == "already_in_progress" {
			msg += " (A resize that is copying or switching keeps the bucket from being deleted, and for 6 hours after the switch from being resized again; check it with: hostwolf apps storage buckets resize-status <bucket>)"
		}
		return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + msg}
	}
	return err
}

func tierMutation(c *Ctx, cl *Client, method, path string, body any) (any, error) {
	r, err := cl.Do(Req{Method: method, Path: path, Body: body, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
	if err != nil {
		return nil, tierError(err)
	}
	return r.Data, nil
}

func tierDone(c *Ctx, d any, header string) error {
	if c.JSON {
		return printJSON(c, d)
	}
	c.Println(header)
	storageText(c, d)
	return nil
}

func validTierSize(c *Ctx) (int, error) {
	n := c.Int("size-gb")
	if n < 1 || n > 1000 {
		return 0, usagef("--size-gb must be a whole number from 1 to 1000")
	}
	return n, nil
}

func runTierCreate(c *Ctx) error {
	tier := strings.ToLower(c.String("tier"))
	if tier != "small" && tier != "big" {
		return usagef("--tier must be small or big")
	}
	if c.String("name") == "" {
		return usagef("--name is required")
	}
	if c.String("server") != "" {
		return usagef("--tier and --server cannot be combined: Small and Big buckets are not on one of your servers")
	}
	body := map[string]any{"name": strings.ToLower(c.String("name")), "tier": tier}
	size := 0
	if tier == "small" {
		n, err := validTierSize(c)
		if err != nil {
			return err
		}
		size = n
		body["size_gb"] = n
	} else if c.IsSet("size-gb") {
		return usagef("--size-gb is only for --tier small")
	}
	label := "Small, " + strconv.Itoa(size) + " GB"
	if tier == "big" {
		label = "Big"
	}
	if !c.Bool("confirm") {
		if c.JSON {
			if err := printJSON(c, map[string]any{"created": false, "confirm_required": true, "name": body["name"], "tier": tier, "size_gb": size}); err != nil {
				return err
			}
		} else {
			kv(c, "  Bucket", str(body, "name"), "  Size", label, "  Price", pricingNote)
		}
		return &ExitError{Code: exitConfirm, Msg: "Not done: this would create the bucket and start billing it.\nRun the same command again with --confirm to go ahead."}
	}
	cl, err := c.apps()
	if err != nil {
		return err
	}
	d, err := tierMutation(c, cl, "POST", "/hostwolf/storage/buckets", body)
	if err != nil {
		return err
	}
	return tierDone(c, d, "Bucket "+str(d, "name")+" is "+firstNonEmpty(str(d, "status"), "being created")+". Use path-style addressing with the address below.")
}

func storageTierCommands() []*Command {
	idem := func(f *flagSet) { f.String("idempotency-key", "", "Reuse on retries so one change never runs twice") }
	resize := &Command{
		Name: "resize", Short: "Move a bucket between Small and Big (shows the price; --confirm to go ahead)", Args: "<bucket>", MinArgs: 1, MaxArgs: 1,
		Long: `Moves a bucket from Small to Big, or from Big to Small (--size-gb is the size to pay for, 1 to 1000;
your files must fit in it). The name, keys and address stay the same. Reads continue; writes wait briefly at the
switch. Billing changes from the moment you ask. For 6 hours afterwards you can undo it (undo-resize); the
bucket can be deleted meanwhile. To change only a Small size use "buckets size".`,
		Examples: []string{"hostwolf apps storage buckets resize uploads --to big --confirm", "hostwolf apps storage buckets resize uploads --to small --size-gb 50 --confirm"},
		Flags: func(f *flagSet) {
			f.String("to", "", "big or small")
			f.Int("size-gb", 0, "Small size in GB, 1 to 1000 (with --to small)")
			confirmFlag(f, "Start the resize at the shown price")
			idem(f)
		},
		Run: func(c *Ctx) error {
			to := strings.ToLower(c.String("to"))
			if to != "big" && to != "small" {
				return usagef("--to must be big or small")
			}
			body := map[string]any{"to_tier": to}
			size := 0
			if to == "small" {
				n, err := validTierSize(c)
				if err != nil {
					return err
				}
				size = n
				body["size_gb"] = n
			} else if c.IsSet("size-gb") {
				return usagef("--size-gb is only for --to small")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveStorageBucket(cl, c.Arg(0))
			if err != nil {
				return err
			}
			if !c.Bool("confirm") {
				cur, err := cl.Get("/hostwolf/storage/buckets/"+pe(id), nil)
				if err != nil {
					return tierError(err)
				}
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "bucket": cur, "to_tier": to, "size_gb": size}); err != nil {
						return err
					}
				} else {
					kv(c, "  Bucket", str(cur, "name"), "  Now", tierName(cur), "  Resize to", map[bool]string{true: "Big", false: "Small, " + strconv.Itoa(size) + " GB"}[to == "big"], "  Price", tierPrice(to, size))
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would resize the bucket and change its billing now.\nRun the same command again with --confirm to go ahead."}
			}
			d, err := tierMutation(c, cl, "POST", "/hostwolf/storage/buckets/"+pe(id)+"/resize", body)
			if err != nil {
				return err
			}
			return tierDone(c, d, "Resize started. Follow it with: hostwolf apps storage buckets resize-status "+c.Arg(0))
		},
	}
	status := &Command{
		Name: "resize-status", Short: "Show the latest resize of a bucket", Args: "<bucket>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveStorageBucket(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/storage/buckets/"+pe(id)+"/resize", nil)
			if err != nil {
				return tierError(err)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			if r := field(d, "resize"); r != nil {
				kv(c, "Size", tierName(d), "Resize", resizeLine(r))
				return nil
			}
			c.Println("This bucket has not been resized.")
			return nil
		},
	}
	undo := &Command{
		Name: "undo-resize", Short: "Move a bucket back during the 6 hours after a resize; needs --confirm", Args: "<bucket>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) { confirmFlag(f, "Undo the resize"); idem(f) },
		Run: func(c *Ctx) error {
			if err := needConfirm(c, "move the bucket back to its previous size (going back to Big is billed again at once)"); err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveStorageBucket(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := tierMutation(c, cl, "POST", "/hostwolf/storage/buckets/"+pe(id)+"/resize/undo", nil)
			if err != nil {
				return err
			}
			return tierDone(c, d, "Undo started.")
		},
	}
	size := &Command{
		Name: "size", Short: "Change a Small bucket's size (billed by the size; --confirm to go ahead)", Args: "<bucket>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Int("size-gb", 0, "New Small size in GB, 1 to 1000")
			confirmFlag(f, "Change the size at the shown price")
			idem(f)
		},
		Run: func(c *Ctx) error {
			n, err := validTierSize(c)
			if err != nil {
				return err
			}
			if !c.Bool("confirm") {
				kv(c, "  New size", strconv.Itoa(n)+" GB", "  Price", tierPrice("small", n))
				return &ExitError{Code: exitConfirm, Msg: "Not done: this would change the size you pay for.\nRun the same command again with --confirm to go ahead."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveStorageBucket(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := tierMutation(c, cl, "PATCH", "/hostwolf/storage/buckets/"+pe(id), map[string]any{"quota_gb": n})
			if err != nil {
				return err
			}
			return tierDone(c, d, "Size changed.")
		},
	}
	return []*Command{resize, status, undo, size}
}

func storageUsageCmd() *Command {
	return &Command{
		Name: "usage", Short: "This month's file storage usage and estimated cost", MaxArgs: 0,
		Long: "Stored data, downloads and an estimate of this month's cost per bucket. The invoice is the authority and can differ.",
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/storage/usage", nil)
			if err != nil {
				return tierError(err)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Printf("File storage usage for %s (%s, estimate):\n", str(d, "month"), firstNonEmpty(str(d, "currency"), "USD"))
			for _, b := range list(field(d, "buckets")) {
				kind := str(b, "tier")
				if deleted, _ := field(b, "deleted").(bool); deleted {
					kind = "deleted"
				}
				c.Printf("  %-24s %-8s stored %s GB, downloads %s GB, about $%s so far\n", str(b, "name"), kind, str(b, "stored_gb"), str(b, "downloads_gb"), str(b, "month_to_date_usd"))
			}
			if t := field(d, "totals"); t != nil {
				c.Printf("  Total: stored %s GB, downloads %s GB, about $%s so far\n", str(t, "stored_gb"), str(t, "downloads_gb"), str(t, "month_to_date_usd"))
			}
			return nil
		},
	}
}
