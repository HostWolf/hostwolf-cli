package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ---- VPS snapshots and automatic backups ----------------------------------------------

func appsVPSCmd() *Command {
	return &Command{
		Name: "vps", Short: "Order a VPS, then firewall, power, snapshots and backups",
		Long: `Your VPS, named by uuid, name or hostname, like in 'hostwolf apps servers'.

'create' orders a VPS, billed per started hour, from creation until deletion
(from account credit; a team without a credit account gets a payment page first). 'firewall'
sets which connections are allowed. 'reboot', 'poweroff', 'poweron' and
'rebuild' run on a VPS you already have, 'reset' hard-resets one that no longer
answers. 'rdns' sets the names its addresses resolve to, 'keys' manages its SSH
keys, 'metrics' shows its CPU, memory, disk and network. Rescue mode, the
browser console, snapshots and automatic backups are here too. Snapshots and
backups cover the VPS's own disk, not its storage volumes.`,
		Default: "list",
		Sub: []*Command{
			appsServerLabelsCmd(true), appsServerProtectCmd(true),
			appsVPSListCmd(), appsVPSGetCmd(), appsVPSCreateCmd(), appsVPSFirewallCmd(),
			appsVPSActionCmd("reboot"), appsVPSActionCmd("poweroff"), appsVPSActionCmd("poweron"), appsVPSActionCmd("rebuild"), appsVPSResetCmd(),
			appsVPSRdnsCmd(), appsVPSMetricsCmd(), appsVPSKeysCmd(), appsVPSRescueCmd(), appsVPSConsoleCmd(), appsVPSSnapshotsCmd(), appsVPSBackupsCmd(),
		},
	}
}

func appsVPSSnapshotsCmd() *Command {
	return &Command{
		Name: "snapshots", Aliases: []string{"snapshot", "snap"}, Short: "Take, list, restore and delete snapshots of a VPS's disk", Default: "list",
		Long: `A snapshot is a copy of the VPS's own disk (not its storage volumes). You can
keep up to 10 per VPS. Each one is billed per GB stored each month; 'list'
shows each snapshot's monthly price. Restoring one replaces the VPS's disk
and keeps its IP addresses. A new VPS made from a snapshot is in the same city.
When you delete a VPS you choose whether its snapshots are kept or deleted.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List a VPS's snapshots, or all of your team's (also kept ones of deleted VPS)", Args: "[vps]", MaxArgs: 1,
				Examples: []string{"hostwolf apps vps snapshots list", "hostwolf apps vps snapshots list my-vps --json"},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					path := "/hostwolf/snapshots"
					if c.Arg(0) != "" {
						v, err := resolveVPS(cl, c.Arg(0))
						if err != nil {
							return err
						}
						path = "/hostwolf/servers/" + pe(str(v, "uuid")) + "/snapshots"
					}
					d, err := cl.Get(path, nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, s := range list(d) {
						if str(s, "status") == "deleted" {
							continue
						}
						rows = append(rows, []string{str(s, "id"), firstNonEmpty(str(s, "name"), "-"), snapshotSource(s), cityText(s),
							gbText(s, "size_gb"), str(s, "status"), fineMoney(s, "monthly_price") + "/mo", str(s, "created_at"), snapshotNote(s)})
					}
					table(c, []string{"SNAPSHOT", "NAME", "FROM VPS", "CITY", "SIZE", "STATUS", "PRICE", "TAKEN", "NOTE"}, rows)
					if p := rateMoney(d, "gb_month_price"); p != "" {
						if len(rows) > 0 {
							c.Println()
						}
						c.Printf("Snapshots cost %s per GB stored a month, the same for every VPS and city.\n", p)
					}
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one snapshot", Args: "<snapshot>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolveSnapshot(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, s)
					}
					kv(c, "Snapshot", str(s, "id"), "Name", str(s, "name"), "Status", str(s, "status"), "From VPS", snapshotSource(s),
						"City", cityText(s), "City key", cityKey(s), "VPS size", strings.ToUpper(str(s, "size")),
						"OS", str(s, "os"), "Size", gbText(s, "size_gb"), "Price", priceText(s), "Taken", str(s, "created_at"), "Note", snapshotNote(s))
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"take", "new"}, Short: "Take a snapshot of a VPS's disk now (billed per GB stored)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
				Long: `Takes a snapshot of the VPS's own disk while it keeps running. The VPS must be
ready; while the snapshot is being taken (a few minutes) the VPS cannot be
restarted, resized or restored. At most 10 snapshots per VPS. The snapshot is
billed per GB stored each month from now; 'snapshots list' shows its price
once it is ready. Requires --confirm before billing starts.`,
				Examples: []string{"hostwolf apps vps snapshots create my-vps --confirm --name \"before upgrade\""},
				Flags: func(f *flagSet) {
					f.String("name", "", "Snapshot name (1-64 letters, digits, spaces, . _ -); default snapshot-YYYYMMDD-HHMM")
					f.String("idempotency-key", "", "Reuse a key when retrying so one snapshot is never taken twice")
					confirmFlag(f, "Take a snapshot and start its storage billing")
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if err := needConfirm(c, "take a VPS snapshot and start billing per GB stored"); err != nil {
						return err
					}
					body := map[string]any{}
					if n := strings.TrimSpace(c.String("name")); n != "" {
						body["name"] = n
					}
					key := firstNonEmpty(c.String("idempotency-key"), newUUID())
					r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/snapshots", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
					if err != nil {
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Snapshot %s (%s) of %s is being taken.\n", str(r.Data, "id"), firstNonEmpty(str(r.Data, "name"), "unnamed"), vpsLabel(v))
					c.Printf("It is billed per GB stored each month. See its size and price with: hostwolf apps vps snapshots list %s\n", str(v, "uuid"))
					return nil
				},
			},
			{
				Name: "restore", Short: "Replace a VPS's disk with a snapshot (keeps its IP); needs --confirm", Args: "<vps> <snapshot>", MinArgs: 2, MaxArgs: 2,
				Long: `Replaces the VPS's whole disk with the snapshot. Everything written to the disk
after the snapshot was taken is lost. The VPS keeps its IP addresses and
hostname, its storage volumes are mounted again, and its OS becomes the
snapshot's OS. The snapshot must fit the VPS's disk, and some snapshots can
only go back onto VPS in the same place (you get an error if so). Without
--confirm nothing is changed.`,
				Examples: []string{"hostwolf apps vps snapshots restore my-vps \"before upgrade\"", "hostwolf apps vps snapshots restore my-vps snap_01J... --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Replace the VPS's disk with the snapshot") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					s, err := resolveSnapshot(cl, c.Arg(1))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						msg := "Not done. Run the same command with --confirm to replace the disk."
						if c.JSON {
							if err := printJSON(c, map[string]any{"restored": false, "confirm_required": true, "server": v, "snapshot": s}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						c.Printf("This would replace the whole disk of VPS %s with snapshot %s:\n", vpsLabel(v), str(s, "id"))
						kv(c, "  Snapshot", firstNonEmpty(str(s, "name"), str(s, "id")), "  Taken", str(s, "created_at"), "  OS after restore", str(s, "os"))
						c.Printf("Everything written to the VPS's disk since the snapshot was taken is lost.\n")
						c.Printf("The VPS keeps its IP addresses; its storage volumes are not changed.\n")
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/restore", Body: map[string]any{"snapshot_id": str(s, "id"), "confirm": true}})
					if err != nil {
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Restoring %s onto %s. The VPS is busy for a few minutes.\n", firstNonEmpty(str(s, "name"), str(s, "id")), vpsLabel(v))
					c.Printf("Follow it with: hostwolf apps servers get %s\n", str(v, "uuid"))
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm"}, Short: "Delete a snapshot for good (its billing stops); needs --confirm", Args: "<snapshot>", MinArgs: 1, MaxArgs: 1,
				Examples: []string{"hostwolf apps vps snapshots delete snap_01J... --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Really delete it") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolveSnapshot(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if err := needConfirm(c, fmt.Sprintf("delete snapshot %s (%s, %s, from %s) for good", str(s, "id"), firstNonEmpty(str(s, "name"), "unnamed"), gbText(s, "size_gb"), snapshotSource(s))); err != nil {
						return err
					}
					r, err := cl.Do(Req{Method: "DELETE", Path: "/hostwolf/snapshots/" + pe(str(s, "id")), Body: map[string]any{"confirm": true}, Idempotent: true})
					if err != nil {
						return vpsError(err, nil)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Snapshot %s is being deleted. Its billing stops now.\n", str(s, "id"))
					return nil
				},
			},
			{
				Name: "new-vps", Aliases: []string{"order"}, Short: "Price a new VPS made from a snapshot and print its order link (never buys)", Args: "<snapshot>", MinArgs: 1, MaxArgs: 1,
				Long: `Prints the console link that opens the VPS order form for a new VPS made from
the snapshot, in the snapshot's city (the city and OS are fixed). The size can
be the snapshot VPS's size or bigger. You review and pay in the console; the
CLI never places an order.`,
				Examples: []string{"hostwolf apps vps snapshots new-vps \"before upgrade\"", "hostwolf apps vps snapshots new-vps snap_01J... --size l --open"},
				Flags: func(f *flagSet) {
					f.String("size", "", "Size: s, m, l, xl or ds, dm, dl, dxl (default: the size the VPS had; the same CPU type, never smaller)")
					f.Bool("open", false, "Open the link in your browser")
				},
				Run: func(c *Ctx) error {
					size := strings.ToLower(c.String("size"))
					if size != "" && !validSize(size) {
						return usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					s, err := resolveSnapshot(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if st := str(s, "status"); st != "ready" {
						return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: snapshot %s is %s; a new VPS can only be made from a ready snapshot.", str(s, "id"), st)}
					}
					region := cityKey(s)
					if region == "" && str(s, "region") == "" {
						return errors.New("the snapshot has no city; open it in the console instead")
					}
					min := strings.ToLower(str(s, "size"))
					if size == "" {
						size = firstNonEmpty(min, "s")
					}
					if validSize(min) && (!sameSizeType(size, min) || sizeRank(size) < sizeRank(min)) {
						return usagef("--size must be %s or bigger of the same CPU type: the snapshot comes from a size %s VPS", strings.ToUpper(min), strings.ToUpper(min))
					}
					regions, rerr := cl.Get("/hostwolf/regions", url.Values{"size": {size}, "kind": {"vps"}})
					var r any
					if rerr == nil {
						for _, x := range list(field(regions, "regions")) {
							if str(x, "id") == region || str(x, "id") == str(s, "region") {
								r = x
							}
						}
					}
					if r != nil {
						region = firstNonEmpty(cityKeyOf(str(r, "id"), str(r, "city")), region)
					}
					if region == "" {
						return errors.New("the snapshot has no city; open it in the console instead")
					}
					link := cl.Base + "/hostwolf/servers?" + url.Values{"kind": {"vps"}, "region": {region}, "size": {size}, "snapshot": {str(s, "id")}}.Encode()
					city := firstNonEmpty(str(r, "city"), cityText(s))
					if c.JSON {
						out := map[string]any{"kind": "vps", "size": size, "region": region, "city": city, "snapshot_id": str(s, "id"), "currency": "USD", "checkout_url": link, "purchased": false}
						if r != nil {
							out["hardware"] = field(r, "hardware")
							out["monthly_price"] = field(r, "monthly_price")
							out["available"] = boolean(r, "available")
						}
						return printJSON(c, out)
					}
					if r != nil && field(r, "monthly_price") != nil {
						specs := ""
						if t := hardwareText(field(r, "hardware")); t != "" {
							specs = " (" + t + ")"
						}
						c.Printf("VPS, size %s%s in %s from snapshot %s: %s a month.\n", strings.ToUpper(size), specs, city, firstNonEmpty(str(s, "name"), str(s, "id")), money(r, "monthly_price"))
						if !boolean(r, "available") {
							c.Printf("This size is sold out in %s right now; try another size or later.\n", city)
						}
					} else {
						c.Printf("VPS, size %s in %s from snapshot %s.\n", strings.ToUpper(size), city, firstNonEmpty(str(s, "name"), str(s, "id")))
					}
					c.Printf("It runs %s and starts with the snapshot's disk. The snapshot itself is kept.\n", firstNonEmpty(str(s, "os"), "the snapshot's OS"))
					c.Printf("Nothing was bought. Finish the order and pay in the console:\n")
					openOrPrint(c, link)
					return nil
				},
			},
		},
	}
}

func appsVPSBackupsCmd() *Command {
	return &Command{
		Name: "backups", Aliases: []string{"backup"}, Short: "Automatic daily backups of a VPS's disk: status, on/off, restore", Default: "list",
		Long: `Automatic backups are copies of the VPS's own disk, the same on every VPS: one
is taken every day and the last 2 are kept. They cost a fixed share of the
VPS's own monthly price, shown before you turn them on. 'run' asks for a
backup now and prints the answer the API sends. Turning backups off deletes
the existing backups.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls", "get", "status"}, Short: "Show whether backups are on, their monthly price and the backups", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get(backupsPath(v), nil)
					if err != nil {
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, d)
					}
					state := firstNonEmpty(str(d, "status"), "off")
					priceLabel := "Price"
					if !boolean(d, "enabled") {
						priceLabel = "Price if turned on"
					}
					kv(c, "VPS", vpsLabel(v), "Automatic backups", state, priceLabel, plusMoney(d, "monthly_price"), "Price rule", backupRule(d),
						"Schedule", "one every day, the last 2 are kept")
					var rows [][]string
					for _, b := range list(field(d, "backups")) {
						rows = append(rows, []string{str(b, "id"), str(b, "created_at"), gbText(b, "size_gb"), str(b, "status")})
					}
					if len(rows) > 0 {
						c.Println()
					}
					table(c, []string{"BACKUP", "TAKEN", "SIZE", "STATUS"}, rows)
					return nil
				},
			},
			{
				Name: "on", Aliases: []string{"enable"}, Short: "Turn automatic backups on (shows the extra monthly price; --confirm to go ahead)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
				Examples: []string{"hostwolf apps vps backups on my-vps", "hostwolf apps vps backups on my-vps --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Turn them on at the quoted price") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					body := map[string]any{"enabled": true}
					if c.Bool("confirm") {
						body["confirm"] = true
					}
					r, err := cl.Do(Req{Method: "PUT", Path: backupsPath(v), Body: body, Idempotent: true})
					if err != nil {
						var ae *APIError
						if errors.As(err, &ae) && ae.ConfirmRequired {
							if c.JSON {
								_ = printJSON(c, ae.Body)
								return &ExitError{Code: exitConfirm}
							}
							if ae.Message != "" {
								c.Printf("%s\n", ae.Message)
							}
							if p := plusMoney(ae.Quote, "monthly_price"); p != "" {
								c.Printf("Automatic backups for %s: %s a month (%s).\n", vpsLabel(v), p, firstNonEmpty(str(ae.Quote, "currency"), "USD"))
							}
							if r := firstNonEmpty(backupRule(ae.Quote), backupRule(ae.Body)); r != "" {
								c.Printf("Price rule: %s.\n", r)
							}
							return &ExitError{Code: exitConfirm, Msg: "Not done. Run the same command with --confirm to turn them on at this price."}
						}
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Automatic backups are being turned on for %s (%s a month). One is taken every day and the last 2 are kept.\n", vpsLabel(v), plusMoney(r.Data, "monthly_price"))
					return nil
				},
			},
			{
				Name: "off", Aliases: []string{"disable"}, Short: "Turn automatic backups off and delete the existing ones; needs --confirm", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
				Long:     "Turning backups off deletes every existing automatic backup of the VPS. Take a snapshot first if you want to keep a copy.",
				Examples: []string{"hostwolf apps vps backups off my-vps --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Turn them off and delete the existing backups") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						cur, err := cl.Get(backupsPath(v), nil)
						if err != nil {
							return vpsError(err, v)
						}
						msg := "Not done. Run the same command with --confirm to turn them off and delete the backups."
						if c.JSON {
							if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "backups": cur}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						if !boolean(cur, "enabled") {
							c.Info("Automatic backups are already off for %s.", vpsLabel(v))
							return nil
						}
						n := len(list(field(cur, "backups")))
						c.Printf("This would turn automatic backups off for %s and delete its %d existing backup(s).\n", vpsLabel(v), n)
						c.Printf("They cannot be restored afterwards. Their extra price (%s a month) stops.\n", plusMoney(cur, "monthly_price"))
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					r, err := cl.Do(Req{Method: "PUT", Path: backupsPath(v), Body: map[string]any{"enabled": false, "confirm": true}, Idempotent: true})
					if err != nil {
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Automatic backups are being turned off for %s; the existing backups are deleted.\n", vpsLabel(v))
					return nil
				},
			},
			{
				Name: "restore", Short: "Replace a VPS's disk with one of its backups (keeps its IP); needs --confirm", Args: "<vps> <backup-id>", MinArgs: 2, MaxArgs: 2,
				Long: `Replaces the VPS's whole disk with the backup. Everything written after the
backup was taken is lost. The VPS keeps its IP addresses and its storage
volumes. Without --confirm nothing is changed.`,
				Examples: []string{"hostwolf apps vps backups restore my-vps bk_0123456789abcdef0123 --confirm"},
				Flags:    func(f *flagSet) { confirmFlag(f, "Replace the VPS's disk with the backup") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					cur, err := cl.Get(backupsPath(v), nil)
					if err != nil {
						return vpsError(err, v)
					}
					var b any
					for _, x := range list(field(cur, "backups")) {
						if str(x, "id") == c.Arg(1) {
							b = x
						}
					}
					if b == nil {
						return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s has no backup %q. See 'hostwolf apps vps backups list %s'.", vpsLabel(v), c.Arg(1), str(v, "uuid"))}
					}
					if !c.Bool("confirm") {
						msg := "Not done. Run the same command with --confirm to replace the disk."
						if c.JSON {
							if err := printJSON(c, map[string]any{"restored": false, "confirm_required": true, "server": v, "backup": b}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						c.Printf("This would replace the whole disk of VPS %s with backup %s (taken %s).\n", vpsLabel(v), str(b, "id"), str(b, "created_at"))
						c.Printf("Everything written to the VPS's disk since then is lost.\n")
						c.Printf("The VPS keeps its IP addresses; its storage volumes are not changed.\n")
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/restore", Body: map[string]any{"backup_id": str(b, "id"), "confirm": true}})
					if err != nil {
						return vpsError(err, v)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Restoring backup %s onto %s. The VPS is busy for a few minutes.\n", str(b, "id"), vpsLabel(v))
					c.Printf("Follow it with: hostwolf apps servers get %s\n", str(v, "uuid"))
					return nil
				},
			},
			{
				Name: "run", Aliases: []string{"now"}, Short: "Ask for a backup now (asks first; --yes to send)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
				Long:     `Sends the request and prints the answer as the API sends it, including a refusal.`,
				Examples: []string{"hostwolf apps vps backups run my-vps", "hostwolf apps vps backups run my-vps --yes"},
				Flags:    func(f *flagSet) { yesFlags(f, "Ask for a backup now") },
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					v, err := resolveVPS(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not sent. Run the same command with --yes to ask for a backup now."}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/backups/run"})
					if err != nil {
						var ae *APIError
						if errors.As(err, &ae) {
							if c.JSON && ae.Body != nil {
								_ = printJSON(c, ae.Body)
							}
							return &ExitError{Code: exitError, Msg: "Error: " + firstNonEmpty(ae.Message, ae.Error())}
						}
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					if msg := str(r.Data, "message"); msg != "" {
						c.Println(msg)
					}
					if st := str(r.Data, "status"); st != "" {
						c.Printf("Status %s\n", st)
					}
					if str(r.Data, "message") == "" && str(r.Data, "status") == "" {
						return printJSON(c, r.Data)
					}
					return nil
				},
			},
		},
	}
}

func backupsPath(v any) string { return "/hostwolf/servers/" + pe(str(v, "uuid")) + "/backups" }

// resolveVPS finds a purchased server by uuid, name or hostname and checks it is a VPS.
func resolveVPS(cl *Client, ref string) (any, error) {
	s, err := resolvePurchased(cl, ref)
	if err != nil {
		return nil, err
	}
	if k := str(s, "kind"); k != "vps" {
		return nil, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %s is not a VPS (it is a %s server); this command is for VPS only.", firstNonEmpty(str(s, "name"), ref), firstNonEmpty(k, "different kind of"))}
	}
	return s, nil
}

// resolveSnapshot finds a team snapshot by id (snap_…) or by name.
func resolveSnapshot(cl *Client, ref string) (any, error) {
	if strings.HasPrefix(strings.ToLower(ref), "snap_") {
		d, err := cl.Get("/hostwolf/snapshots/"+pe(ref), nil)
		if err == nil {
			return d, nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}
	all, err := cl.Get("/hostwolf/snapshots", nil)
	if err != nil {
		return nil, err
	}
	var hits []any
	for _, s := range list(all) {
		if str(s, "status") == "deleted" {
			continue
		}
		if strings.EqualFold(str(s, "id"), ref) {
			return s, nil
		}
		if strings.EqualFold(str(s, "name"), ref) {
			hits = append(hits, s)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return nil, &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: no snapshot called %q. See 'hostwolf apps vps snapshots list'.", ref)}
	}
	return nil, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %d snapshots are called %q; use the snapshot id (snap_…).", len(hits), ref)}
}

func vpsLabel(v any) string {
	name := firstNonEmpty(str(v, "name"), str(v, "uuid"))
	if h := str(v, "hostname"); h != "" && h != name {
		return name + " (" + h + ")"
	}
	return name
}

func snapshotSource(s any) string {
	h := firstNonEmpty(str(s, "server_hostname"), str(s, "server_uuid"), "-")
	if str(s, "server_uuid") == "" {
		return h + " (deleted)"
	}
	return h
}

func snapshotNote(s any) string {
	var parts []string
	if boolean(s, "kept") {
		parts = append(parts, "kept")
	}
	if p := str(s, "purge_at"); p != "" {
		parts = append(parts, "deleted on "+p)
	}
	return strings.Join(parts, ", ")
}

func priceText(s any) string {
	if m := fineMoney(s, "monthly_price"); m != "" {
		return m + " a month"
	}
	return ""
}

func gbText(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return "-"
	}
	return fmt.Sprintf("%.2f GB", f)
}

// rateMoney formats a per-GB rate with up to 4 decimals ("$0.0619", "$0.05").
func rateMoney(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	t := strings.TrimRight(fmt.Sprintf("%.4f", f), "0")
	if i := strings.IndexByte(t, '.'); i >= 0 && len(t)-i-1 < 2 {
		t += strings.Repeat("0", 2-(len(t)-i-1))
	}
	return "$" + t
}

// fineMoney is money() with 4 decimals for amounts under one cent.
func fineMoney(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	if f > 0 && f < 0.01 {
		return fmt.Sprintf("$%.4f", f)
	}
	return fmt.Sprintf("$%.2f", f)
}

func plusMoney(v any, path string) string {
	if m := fineMoney(v, path); m != "" {
		return "+" + m
	}
	return ""
}

// sizeRanks: shared s/m/l/xl and dedicated ds/dm/dl/dxl are RAM slots (4/8/16/32 GB). The rank grows with the RAM inside one CPU type; a bigger rank of
// the OTHER type is not "bigger" (a snapshot restore and a resize stay inside the type), so sizeRank compares only inside a type (see sameSizeType).
var sizeRanks = map[string]int{"s": 1, "m": 2, "l": 3, "xl": 4, "ds": 1, "dm": 2, "dl": 3, "dxl": 4}

func sizeRank(s string) int { return sizeRanks[s] }

func sameSizeType(a, b string) bool { return strings.HasPrefix(a, "d") == strings.HasPrefix(b, "d") }

// backupRule is the backup price rule ("20% of the VPS's monthly price"); empty when the API does not say.
func backupRule(v any) string {
	f, ok := num(v, "percent_of_vps_price")
	if !ok || f <= 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64) + "% of the VPS's monthly price"
}

func backupsOffErr(v any) error {
	return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: automatic backups are off for %s. Turn them on first: hostwolf apps vps backups on %s", vpsLabel(v), str(v, "uuid"))}
}

// apiCode is the machine-readable code of an API error body (error_code, code or error).
func apiCode(ae *APIError) string {
	return firstNonEmpty(str(ae.Body, "error_code"), str(ae.Body, "code"), str(ae.Body, "error"))
}

// vpsError adds a next step to the snapshot/backup API errors the user can act on.
func vpsError(err error, v any) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch apiCode(ae) {
	case "snapshot_limit":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nA VPS can have at most 10 snapshots (a team 50). Delete an old one first: hostwolf apps vps snapshots delete <snapshot> --confirm", firstNonEmpty(ae.Message, "snapshot limit reached"))}
	case "busy":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nThe VPS is busy (a snapshot, restore or other change is running). Try again in a few minutes.", firstNonEmpty(ae.Message, "busy"))}
	case "unsupported":
		if v != nil {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nTo keep a copy right now, take a snapshot: hostwolf apps vps snapshots create %s", firstNonEmpty(ae.Message, "not available"), str(v, "uuid"))}
		}
	case "rescue_active":
		if v != nil {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s is in rescue mode. Leave it first: hostwolf apps vps rescue off %s", firstNonEmpty(ae.Message, "rescue mode is on"), vpsLabel(v), str(v, "uuid"))}
		}
	case "off":
		if v != nil {
			return backupsOffErr(v)
		}
	}
	return err
}

// snapshotsChoice reads the 422 snapshots_choice_required body of a VPS delete.
func snapshotsChoice(body any) (count int, price string) {
	if l, ok := field(body, "snapshots").([]any); ok {
		total := 0.0
		for _, s := range l {
			if f, ok := num(s, "monthly_price"); ok {
				total += f
			}
		}
		return len(l), fineMoney(map[string]any{"p": total}, "p")
	}
	for _, p := range []string{"snapshots.count", "snapshot_count", "count"} {
		if f, ok := num(body, p); ok {
			count = int(f)
			break
		}
	}
	for _, p := range []string{"snapshots.monthly_price", "snapshot_monthly_price", "monthly_price"} {
		if m := fineMoney(body, p); m != "" {
			price = m
			break
		}
	}
	return count, price
}

// ---- order, firewall and power -------------------------------------------------------

type repeatable []string

func (r *repeatable) String() string { return strings.Join(*r, ",") }
func (r *repeatable) Set(v string) error {
	*r = append(*r, v)
	return nil
}

func repeated(c *Ctx, name string) []string {
	v, _ := c.fs.Lookup(name).Value.(*repeatable)
	if v == nil {
		return nil
	}
	return append([]string(nil), (*v)...)
}

var (
	labelKeyRe       = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,61}[a-z0-9])?$`)
	labelValueRe     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)
	idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
)

func parseLabels(pairs []string) (map[string]string, error) {
	if len(pairs) > 20 {
		return nil, usagef("at most 20 --label values")
	}
	out := map[string]string{}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !labelKeyRe.MatchString(k) || !labelValueRe.MatchString(v) {
			return nil, usagef("--label must be key=value: a lowercase key and a value of letters, digits, . _ or -")
		}
		out[k] = v
	}
	return out, nil
}

func labelsText(v any) string {
	m, ok := field(v, "labels").(map[string]any)
	if !ok || len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+fmt.Sprint(m[k]))
	}
	return strings.Join(parts, ",")
}

func agentMode(v any) string {
	return firstNonEmpty(str(v, "agent"), str(v, "agent_mode"))
}

func firewallSummary(v any) string {
	if _, ok := field(v, "firewall").(map[string]any); !ok {
		return ""
	}
	in, inOK := num(v, "firewall.inbound")
	out, outOK := num(v, "firewall.outbound")
	if !inOK || !outOK {
		return ""
	}
	return fmt.Sprintf("%g inbound, %g outbound", in, out)
}

func readSSHPublicKeys(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, usagef("pass an SSH key: --ssh-key-file (a public key, a .pub file) or --ssh-key NAME (a key the team saved)")
	}
	if len(paths) > 20 {
		return nil, usagef("at most 20 --ssh-key-file files")
	}
	var keys []string
	for _, p := range paths {
		b, err := readFile(p)
		if err != nil {
			return nil, fmt.Errorf("could not read %s: %w", p, err)
		}
		text := string(b)
		if strings.Contains(text, "PRIVATE KEY") {
			return nil, usagef("%s looks like a private key. Pass the public key (.pub file)", p)
		}
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !strings.HasPrefix(line, "ssh-") && !strings.HasPrefix(line, "ecdsa-") && !strings.HasPrefix(line, "sk-") {
				return nil, usagef("%s is not an OpenSSH public key", p)
			}
			keys = append(keys, line)
		}
	}
	if len(keys) < 1 || len(keys) > 20 {
		return nil, usagef("pass 1 to 20 SSH public keys")
	}
	return keys, nil
}

func readUserData(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	b, err := readFile(path)
	if err != nil {
		return "", fmt.Errorf("could not read %s: %w", path, err)
	}
	if len(b) > 16*1024 {
		return "", usagef("--user-data-file must be at most 16 KiB")
	}
	s := string(b)
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if !strings.HasPrefix(trimmed, "#cloud-config") && !strings.HasPrefix(trimmed, "#!") {
		return "", usagef("--user-data-file must be a #cloud-config document or a #! script")
	}
	return s, nil
}

func appsVPSCreateCmd() *Command {
	return &Command{
		Name: "create", Aliases: []string{"order"}, Short: "Order a VPS (from account credit, or by card without a credit account)", MaxArgs: 0,
		Long: `Orders one or more VPS, billed per started hour, from creation until deletion.
A team that pays from credit needs a full month of the price in it: the VPS is
created at once, or nothing is ordered. A team without a credit account (or with
a suspended one) gets a payment page where card payments are available: the order
is waiting for payment and nothing is created until it is paid (one VPS per
order; an unpaid order expires after 24 hours). It
shows the price first and orders only after you confirm: type yes at the
prompt, or pass --yes (needed in scripts and with --json). Pass an operating system or a
snapshot, and at least one SSH key: a public key file (--ssh-key-file) and/or a
key the team saved (--ssh-key NAME, see 'hostwolf apps ssh-keys list'), at most 20
in all. The same --idempotency-key with the
same order is safe to retry; a new key is used when you leave it out.

--placement-group 1 and 2 are two independent infrastructure groups. any lets
Hostwolf choose. --minimal-boot skips the package upgrade. --minimal-agent
installs the smaller agent.`,
		Examples: []string{
			"hostwolf apps vps create --size s --region nuremberg --os ubuntu-24.04 --ssh-key-file ~/.ssh/id_ed25519.pub",
			"hostwolf apps vps create --size s --region nuremberg --os ubuntu-24.04 --ssh-key laptop --ssh-key ci",
			"hostwolf apps vps create --size s --region nuremberg --snapshot snap_01J --ssh-key-file ~/.ssh/id_ed25519.pub --label env=prod --count 2 --minimal-boot --placement-group 1",
		},
		Flags: func(f *flagSet) {
			f.String("size", "", "Size: s, m, l, xl (shared) or ds, dm, dl, dxl (dedicated); 4/8/16/32 GB RAM")
			f.String("region", "", "City key, e.g. nuremberg (see hostwolf apps servers regions --kind vps)")
			f.String("os", "", "Operating system id. Pass this or --snapshot")
			f.String("snapshot", "", "Snapshot id to create the VPS from. Pass this or --os")
			f.String("max-price", "", maxPriceHelp+" (for --count above 1, the total)")
			f.Var(new(repeatable), "ssh-key-file", "Public SSH key file (repeatable)")
			f.Var(new(repeatable), "ssh-key", "Name or id of a key the team saved (repeatable; at least one key in all, at most 20)")
			yesFlags(f, "Order at the displayed price")
			f.String("firewall-file", "", "JSON file of firewall rules")
			f.String("user-data-file", "", "Cloud-init file: a #cloud-config document or a #! script, at most 16 KiB")
			f.Var(new(repeatable), "label", "Label key=value (repeatable, at most 20)")
			f.Int("count", 1, "How many VPS to order (1-20)")
			f.Bool("minimal-boot", false, "Skip the package upgrade at first boot")
			f.Bool("minimal-agent", false, "Install the smaller agent")
			f.String("placement-group", "", "any, 1 or 2. 1 and 2 are two independent infrastructure groups")
			f.String("idempotency-key", "", "Reuse a key when retrying so one order is never placed twice")
			f.Bool("open", false, "Open the payment page in your browser, when the order needs one")
		},
		Run: func(c *Ctx) error {
			size := strings.ToLower(strings.TrimSpace(c.String("size")))
			if !validSize(size) {
				return usagef("--size must be s, m, l, xl, ds, dm, dl or dxl")
			}
			region := strings.TrimSpace(c.String("region"))
			if region == "" {
				return usagef("--region is required (a city key, e.g. nuremberg)")
			}
			osName := strings.TrimSpace(c.String("os"))
			snap := strings.TrimSpace(c.String("snapshot"))
			if (osName == "") == (snap == "") {
				return usagef("pass --os or --snapshot, and not both")
			}
			var keys []string
			savedRefs := repeated(c, "ssh-key")
			if len(savedRefs) == 0 || len(repeated(c, "ssh-key-file")) > 0 {
				var err error
				if keys, err = readSSHPublicKeys(repeated(c, "ssh-key-file")); err != nil {
					return err
				}
			}
			if len(keys)+len(savedRefs) > 20 {
				return usagef("at most 20 SSH keys in all (--ssh-key-file and --ssh-key together)")
			}
			userData, err := readUserData(c.String("user-data-file"))
			if err != nil {
				return err
			}
			labels, err := parseLabels(repeated(c, "label"))
			if err != nil {
				return err
			}
			count := c.Int("count")
			if count < 1 || count > 20 {
				return usagef("--count must be from 1 to 20")
			}
			group := strings.TrimSpace(c.String("placement-group"))
			if group != "" && group != "any" && group != "1" && group != "2" {
				return usagef("--placement-group must be any, 1 or 2")
			}
			key := strings.TrimSpace(c.String("idempotency-key"))
			if key == "" {
				key = newUUID()
			}
			if !idempotencyKeyRe.MatchString(key) {
				return usagef("--idempotency-key must be 8-64 letters, digits or dashes")
			}
			var firewall *fwDoc
			if c.String("firewall-file") != "" {
				firewall, err = readFirewallFile(c.String("firewall-file"))
				if err != nil {
					return err
				}
			}
			body := map[string]any{"kind": "vps", "size": size, "region": region, "count": count}
			if err := applyMaxPrice(c, body); err != nil {
				return err
			}
			if len(keys) > 0 {
				body["ssh_public_keys"] = keys
			}
			if firewall != nil {
				body["firewall"] = firewall
			}
			if osName != "" {
				body["os"] = osName
			}
			if snap != "" {
				body["snapshot_id"] = snap
			}
			if userData != "" {
				body["user_data"] = userData
			}
			if len(labels) > 0 {
				body["labels"] = labels
			}
			if c.Bool("minimal-boot") {
				body["boot"] = "minimal"
			}
			if c.Bool("minimal-agent") {
				body["agent"] = "minimal"
			}
			if group != "" {
				body["placement_group"] = group
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			if len(savedRefs) > 0 {
				var ids []any
				for _, ref := range savedRefs {
					k, err := resolveTeamSSHKey(cl, ref)
					if err != nil {
						return err
					}
					ids = append(ids, k.(map[string]any)["id"])
				}
				body["ssh_key_ids"] = ids
			}
			regions, err := cl.Get("/hostwolf/regions", url.Values{"size": {size}, "kind": {"vps"}})
			if err != nil {
				return err
			}
			// A VPS made from a snapshot is created in the snapshot's city, whatever --region says: do not quote another one.
			if snap != "" {
				if s, err := resolveSnapshot(cl, snap); err == nil {
					if from := str(s, "region"); from != "" && !strings.Contains(from, ":") && !strings.EqualFold(from, region) && !strings.EqualFold(str(s, "city"), region) {
						return usagef("this snapshot is in %s, so the VPS is created there: run the command with --region %s", firstNonEmpty(str(s, "city"), from), from)
					}
				}
			}
			quote, err := pickRegion(list(field(regions, "regions")), region)
			if err != nil {
				return err
			}
			hourly, hok := num(quote, "hourly_price")
			monthly, mok := num(quote, "monthly_price")
			if !hok || !mok {
				return errors.New("Price is unavailable; no order was placed.")
			}
			fmt.Fprintf(c.Env.Stderr, "%d VPS: $%.6f per hour and $%.2f per month each. Billed per started hour, from creation until deletion.\n", count, hourly, monthly)
			if err := askYes(c, "order the VPS at this price"); err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/servers", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return orderError(retryKeyError(err, key))
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			if u := str(r.Data, "checkout_url"); u != "" {
				return vpsAwaitsPayment(c, r.Data, u, region, size)
			}
			servers := list(field(r.Data, "servers"))
			if len(servers) == 0 {
				servers = list(r.Data)
			}
			n := len(servers)
			if n == 0 {
				n = count
			}
			c.Printf("Ordered %d VPS in %s, size %s, billed per started hour, from creation until deletion, from account credit.\n", n, region, strings.ToUpper(size))
			for _, s := range servers {
				c.Printf("  %s  %s  %s\n", str(s, "uuid"), firstNonEmpty(str(s, "name"), "-"), firstNonEmpty(str(s, "status"), "creating"))
			}
			if id := str(firstServer(servers), "uuid"); id != "" {
				c.Printf("Follow it with: hostwolf apps vps get %s\n", id)
			}
			return nil
		},
	}
}

// vpsAwaitsPayment reports an order of a team without account credit: nothing is running until the payment page is paid.
func vpsAwaitsPayment(c *Ctx, data any, link, region, size string) error {
	c.Printf("Waiting for payment: your VPS order in %s, size %s, is saved but the server is not being created yet.\n", region, strings.ToUpper(size))
	c.Printf("Pay here to start it (an unpaid order expires after 24 hours):\n")
	openOrPrint(c, link)
	if id := str(firstServer(list(field(data, "servers"))), "uuid"); id != "" {
		c.Printf("Server %s: waiting for payment.\n", id)
		c.Printf("Get the payment page again with: hostwolf apps servers checkout %s --yes\n", id)
	}
	return nil
}

func firstServer(servers []any) any {
	if len(servers) == 0 {
		return nil
	}
	return servers[0]
}

// retryKeyError: an order refused before anything was bought because the account limits could not be checked (503
// capacity_check_unavailable) is asked again with the SAME key, so the error names the key (the CLI made it up when none was given).
func retryKeyError(err error, key string) error {
	var ae *APIError
	if key == "" || !errors.As(err, &ae) {
		return err
	}
	// No answer: the order may exist. Only the same key is safe to send again.
	if ae.Code == "network_error" && ae.Status == 0 {
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s If you run the command again, add --idempotency-key %s so nothing is bought twice.", ae.Message, key)}
	}
	if ae.Status == 402 {
		ae.Body = withKey(ae.Body, key)
		return ae
	}
	if !ae.IsCapacityCheckUnavailable() {
		return err
	}
	wait := ae.RetryAfter
	if wait <= 0 {
		wait = 60
	}
	return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the account limits could not be checked right now; nothing was ordered or charged. Try again in about %d seconds with the same command and --idempotency-key %s.", wait, key)}
}

// neededText names the amount the API says is missing (needed_usd of a 402 insufficient_credit): " (add $26.50)"; empty when the answer has none.
func neededText(ae *APIError) string {
	if f, ok := num(ae.Body, "needed_usd"); ok && f > 0 {
		return fmt.Sprintf(" (add $%.2f)", f)
	}
	return ""
}

// withKey keeps the order's Idempotency-Key with the API's answer, so the refusal can name it.
func withKey(body any, key string) any {
	m, _ := body.(map[string]any)
	out := map[string]any{"cli_idempotency_key": key}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func keyHint(ae *APIError) string {
	if k := str(ae.Body, "cli_idempotency_key"); k != "" {
		return " with --idempotency-key " + k
	}
	return " with the same --idempotency-key"
}

func orderError(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	code := apiCode(ae)
	switch {
	case ae.Status == 402 || code == "insufficient_credit":
		return &ExitError{Code: exitError, Msg: "Error: account credit does not cover this order" + neededText(ae) + ". Add credit in the console, then run the command again" + keyHint(ae) + "."}
	case code == "quota":
		return &ExitError{Code: exitError, Msg: "Error: this team has reached its server limit."}
	case code == "idempotency_conflict":
		return &ExitError{Code: exitError, Msg: "Error: that idempotency key was already used for a different order. Use a new --idempotency-key."}
	case code == "identity_required":
		return &ExitError{Code: exitAuth, Msg: "Error: verify your identity in the console before ordering a server."}
	}
	return err
}

func appsVPSFirewallCmd() *Command {
	return &Command{
		Name: "firewall", Short: "Show, replace or clear a VPS firewall", Default: "get",
		Long: `A firewall that is set denies inbound except the rules you list. Empty outbound
allows outbound. TCP port 25 outbound is always denied. Clearing the firewall
allows inbound again. rules.json is {"inbound":[{"protocol":"tcp","ports":"22","sources":["0.0.0.0/0"]}],"outbound":[]}.`,
		Examples: []string{
			"hostwolf apps vps firewall get my-vps",
			"hostwolf apps vps firewall set my-vps --file rules.json",
			"hostwolf apps vps firewall clear my-vps",
		},
		Sub: []*Command{appsVPSFirewallGetCmd(), appsVPSFirewallSetCmd(), appsVPSFirewallClearCmd()},
	}
}

func appsVPSFirewallGetCmd() *Command {
	return &Command{
		Name: "get", Aliases: []string{"show"}, Short: "Show a VPS firewall", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/servers/"+pe(str(v, "uuid"))+"/firewall", nil)
			if err != nil {
				return orderError(err)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			return printFirewall(c, v, d)
		},
	}
}

func appsVPSFirewallSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Replace a VPS firewall from a JSON file", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.String("file", "", "JSON file of inbound and outbound rules")
			f.Bool("confirm-no-ssh", false, "Apply rules that let no SSH (tcp port 22) in, which locks you out of the VPS until you clear the firewall")
		},
		Run: func(c *Ctx) error {
			rules, err := readFirewallFile(c.String("file"))
			if err != nil {
				return err
			}
			rules.ConfirmNoSSH = c.Bool("confirm-no-ssh")
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PUT", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/firewall", Body: rules, Idempotent: true})
			if err != nil {
				return orderError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Firewall on %s is %s.\n", vpsLabel(v), firstNonEmpty(str(r.Data, "status"), "saved"))
			c.Printf("Inbound is denied except the rules you listed. Empty outbound allows outbound. TCP port 25 outbound stays blocked.\n")
			return nil
		},
	}
}

func appsVPSFirewallClearCmd() *Command {
	return &Command{
		Name: "clear", Short: "Remove a VPS firewall so inbound is allowed again", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "DELETE", Path: "/hostwolf/servers/" + pe(str(v, "uuid")) + "/firewall", Idempotent: true})
			if err != nil {
				return orderError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Firewall on %s is cleared. Inbound is allowed. TCP port 25 outbound stays blocked.\n", vpsLabel(v))
			return nil
		},
	}
}

func printFirewall(c *Ctx, v, d any) error {
	status := str(d, "status")
	rules := field(d, "rules")
	if rules == nil {
		c.Printf("No firewall is set on %s.\n", vpsLabel(v))
		c.Printf("Inbound is allowed. TCP port 25 outbound stays blocked.\n")
		return nil
	}
	c.Printf("Firewall on %s: %s\n", vpsLabel(v), firstNonEmpty(status, "set"))
	if errText := str(d, "error"); errText != "" {
		c.Printf("Error: %s\n", errText)
	}
	c.Printf("Inbound\n")
	printFirewallRules(c, field(rules, "inbound"), true)
	c.Printf("Outbound\n")
	if len(list(field(rules, "outbound"))) == 0 {
		c.Printf("  all except TCP port 25\n")
	} else {
		printFirewallRules(c, field(rules, "outbound"), false)
		c.Printf("  TCP port 25 stays blocked\n")
	}
	return nil
}

func printFirewallRules(c *Ctx, rules any, inbound bool) {
	rows := list(rules)
	if len(rows) == 0 {
		c.Printf("  (none)\n")
		return
	}
	for _, rule := range rows {
		addrs := list(field(rule, "sources"))
		if !inbound {
			addrs = list(field(rule, "destinations"))
		}
		var cidrs []string
		for _, a := range addrs {
			cidrs = append(cidrs, fmt.Sprint(a))
		}
		ports := str(rule, "ports")
		if ports == "" {
			ports = "all"
		}
		c.Printf("  %s  %s  %s\n", str(rule, "protocol"), ports, strings.Join(cidrs, ", "))
	}
}

type fwRule struct {
	Protocol     string   `json:"protocol"`
	Ports        string   `json:"ports,omitempty"`
	Sources      []string `json:"sources,omitempty"`
	Destinations []string `json:"destinations,omitempty"`
}

type fwDoc struct {
	Inbound  []fwRule `json:"inbound"`
	Outbound []fwRule `json:"outbound"`
	// ConfirmNoSSH is the explicit yes to rules that let no SSH in (they lock you out of the VPS until the firewall is cleared).
	ConfirmNoSSH bool `json:"confirm_no_ssh,omitempty"`
}

func readFirewallFile(path string) (*fwDoc, error) {
	if strings.TrimSpace(path) == "" {
		return nil, usagef("--file is required")
	}
	b, err := readFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", path, err)
	}
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return nil, usagef("that file is null. To remove the firewall, run firewall clear")
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return nil, usagef("--file must be JSON with inbound and outbound rules")
	}
	if _, ok := raw["inbound"]; !ok {
		return nil, usagef("--file must include inbound")
	}
	if _, ok := raw["outbound"]; !ok {
		return nil, usagef("--file must include outbound")
	}
	var doc fwDoc
	if json.Unmarshal(b, &doc) != nil {
		return nil, usagef("--file must be JSON with inbound and outbound rules")
	}
	if err := checkFirewallRules(doc.Inbound, true); err != nil {
		return nil, err
	}
	if err := checkFirewallRules(doc.Outbound, false); err != nil {
		return nil, err
	}
	return &doc, nil
}

func checkFirewallRules(rules []fwRule, inbound bool) error {
	if len(rules) > 50 {
		return usagef("at most 50 rules in each direction")
	}
	for _, rule := range rules {
		switch rule.Protocol {
		case "tcp", "udp", "icmp":
		default:
			return usagef("protocol must be tcp, udp or icmp")
		}
		if rule.Protocol == "icmp" && rule.Ports != "" {
			return usagef("icmp rules do not take ports")
		}
		addrs := rule.Sources
		what := "sources"
		if !inbound {
			addrs = rule.Destinations
			what = "destinations"
		}
		if inbound && len(rule.Destinations) > 0 {
			return usagef("inbound rules use sources, not destinations")
		}
		if !inbound && len(rule.Sources) > 0 {
			return usagef("outbound rules use destinations, not sources")
		}
		if len(addrs) == 0 || len(addrs) > 20 {
			return usagef("each rule needs 1 to 20 %s", what)
		}
	}
	return nil
}

func appsVPSActionCmd(action string) *Command {
	short := map[string]string{
		"reboot":   "Reboot a VPS (needs --yes)",
		"poweroff": "Power off a VPS (needs --yes)",
		"poweron":  "Power on a VPS (needs --yes)",
		"rebuild":  "Wipe a VPS disk and install an operating system (needs --os and --yes)",
	}[action]
	cmd := &Command{
		Name: action, Short: short, Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps vps " + action + " my-vps --yes"},
	}
	if action == "reboot" {
		cmd.Aliases = []string{"restart"}
	}
	if action == "poweroff" {
		cmd.Aliases = []string{"power-off", "off"}
	}
	if action == "poweron" {
		cmd.Aliases = []string{"power-on", "on"}
	}
	// These commands do not ask: without --yes they only say what they would do and exit with code 3.
	cmd.Flags = func(f *flagSet) {
		f.Bool("yes", false, "Go ahead; without it the command only says what it would do")
		f.Bool("confirm", false, "Same as --yes")
		if action == "rebuild" {
			f.String("os", "", "Operating system id to install. The disk is wiped")
		}
	}
	cmd.Run = func(c *Ctx) error {
		osName := ""
		if action == "rebuild" {
			osName = strings.TrimSpace(c.String("os"))
			if osName == "" {
				return usagef("--os is required to rebuild a VPS. The disk is wiped")
			}
		}
		if !c.Bool("yes") && !c.Bool("confirm") {
			what := map[string]string{
				"reboot":   "reboot",
				"poweroff": "power off",
				"poweron":  "power on",
				"rebuild":  "rebuild and wipe the disk of",
			}[action]
			msg := "Not done. Run the same command with --yes to go ahead."
			if c.JSON {
				if err := printJSON(c, map[string]any{"done": false, "confirm_required": true, "action": action}); err != nil {
					return err
				}
				return &ExitError{Code: exitConfirm, Msg: msg}
			}
			if action == "rebuild" {
				c.Printf("This would rebuild the VPS and wipe its disk, then install %s.\n", osName)
			} else {
				c.Printf("This would %s the VPS.\n", what)
			}
			return &ExitError{Code: exitConfirm, Msg: msg}
		}
		cl, err := c.apps()
		if err != nil {
			return err
		}
		v, err := resolveVPS(cl, c.Arg(0))
		if err != nil {
			return err
		}
		body := map[string]any{"action": action}
		if action == "rebuild" {
			body["os"] = osName
			body["confirm"] = true
		}
		r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/vps/" + pe(str(v, "uuid")) + "/actions", Body: body})
		if err != nil {
			return vpsError(orderError(err), v)
		}
		if c.JSON {
			return printJSON(c, r.Data)
		}
		verb := map[string]string{"reboot": "Reboot", "poweroff": "Power off", "poweron": "Power on", "rebuild": "Rebuild"}[action]
		c.Printf("%s of %s has started. The VPS is busy until it is ready.\n", verb, vpsLabel(v))
		if action == "rebuild" {
			c.Printf("The disk is wiped and %s is installed.\n", osName)
		}
		c.Printf("Follow it with: hostwolf apps vps get %s\n", str(v, "uuid"))
		return nil
	}
	return cmd
}
