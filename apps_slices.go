package main

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// A slice is a small always-on container machine rented by the hour. The commands below talk to
// /hostwolf/slices and /hostwolf/slice-volumes. Plain reads and deletes are rows of sliceRoutes, so a
// new route is one line there; create, exec, logs and files have their own code.

type sliceList []string

func (s *sliceList) String() string     { return strings.Join(*s, ",") }
func (s *sliceList) Set(v string) error { *s = append(*s, v); return nil }

// sliceSizeAPI maps a size name to its API name (both are accepted wherever a size is given).
var sliceSizeAPI = map[string]string{"small": "0.5x512", "compact": "1x512", "medium": "1x1024", "large": "2x2048", "xlarge": "2x4096"}

const slicePricingNote = "see app.hostwolf.net/pricing (Slices)"

type sliceRoute struct {
	group, action string // group "" is slices itself, "volumes" is /slice-volumes
	method        string
	path          string // %s is replaced by the escaped id argument
	args          string
	short         string
	destructive   bool
	query         []string // query flags forwarded by name (string flags)
	columns       []string // table columns (JSON field names) for list answers
}

var sliceRoutes = []sliceRoute{
	{"", "sizes", "GET", "/hostwolf/slices/sizes", "", "List the sizes with CPU, RAM, disk and price", false, nil, []string{"id", "vcpu", "ram_mib", "disk_gb", "price_monthly", "price_hourly"}},
	{"", "list", "GET", "/hostwolf/slices", "", "List your slices (one workspace; filter by state and label)", false, []string{"workspace", "state", "cursor", "limit"}, []string{"id", "name", "state", "size", "image", "started_at", "charged_usd"}},
	{"", "get", "GET", "/hostwolf/slices/%s", "<slice>", "Show one slice: state, size, endpoints, volumes and price", false, nil, nil},
	{"", "delete", "DELETE", "/hostwolf/slices/%s", "<slice>", "Delete a slice and wipe its disk; billing stops at once (needs --confirm)", true, nil, nil},
	{"volumes", "list", "GET", "/hostwolf/slice-volumes", "", "List your persistent volumes for slices", false, nil, []string{"id", "name", "size_gb", "state", "lease.state", "attached_to", "fast_writes", "fast_writes_note"}},
	{"volumes", "get", "GET", "/hostwolf/slice-volumes/%s", "<volume>", "Show one volume", false, nil, nil},
	{"volumes", "delete", "DELETE", "/hostwolf/slice-volumes/%s", "<volume>", "Delete a volume and its data (refused while attached; needs --confirm)", true, nil, nil},
	{"images", "list", "GET", "/hostwolf/slices/images", "", "List the images a slice can start from (catalog and your own)", false, []string{"workspace"}, []string{"id", "name", "kind", "size_bytes", "used_by"}},
	{"images", "get", "GET", "/hostwolf/slices/images/%s", "<image>", "Show one of your images: state, digest, size", false, nil, nil},
	{"images", "rm", "DELETE", "/hostwolf/slices/images/%s", "<image>", "Delete an image of your own; its storage billing stops (needs --confirm)", true, nil, nil},
	{"builds", "get", "GET", "/hostwolf/slices/builds/%s", "<build>", "Show a build: status, image and error", false, nil, nil},
	{"builds", "cancel", "POST", "/hostwolf/slices/builds/%s/cancel", "<build>", "Cancel a running build", false, nil, nil},
}

func appsSlicesCmd() *Command {
	groups := map[string]*Command{
		"volumes": {Name: "volumes", Short: "Persistent volumes for slices", Default: "list"},
		"images":  {Name: "images", Short: "The images a slice starts from: the catalog and your own", Default: "list"},
		"builds":  {Name: "builds", Short: "Build an image of your own from a Dockerfile"},
	}
	root := &Command{Name: "slices", Short: "Slices: small container machines billed by the hour", Default: "list",
		Long: `A slice is a container machine with a fixed CPU, RAM and disk size, billed by the hour from the start until
you delete it. A durable slice (the default) stays up until deleted and restarts on its own after a failure; a
short-lived one (--no-durable with --timeout) ends after its timeout. The first start can take a few minutes while
a machine is made ready. Data that must outlive a slice goes on a persistent volume (not for many small files: keep node_modules, build output and checkouts on the slice's own disk). Slices stop when the account credit runs out.
Work is split into workspaces (--workspace, default 'default').`}
	for _, r := range sliceRoutes {
		cmd := sliceRouteCommand(r)
		if g, ok := groups[r.group]; ok {
			g.Sub = append(g.Sub, cmd)
		} else {
			root.Sub = append(root.Sub, cmd)
		}
	}
	groups["volumes"].Sub = append(groups["volumes"].Sub, sliceVolumeCreateCmd(), sliceVolumeGrowCmd(), sliceVolumeUpdateCmd())
	groups["images"].Sub = append(groups["images"].Sub, sliceImageImportCmd())
	groups["builds"].Sub = append(groups["builds"].Sub, sliceBuildStartCmd(), sliceBuildLogsCmd())
	root.Sub = append(root.Sub, sliceCreateCmd(), sliceExecCmd(), sliceExecsCmd(), sliceLogsCmd(), sliceFilesCmd(), sliceTicketCmd(), sliceRouteTokensCmd(),
		sliceRestartCmd(), sliceEventsCmd(), sliceUsageCmd(), sliceWorkspacesCmd(), groups["volumes"], groups["images"], groups["builds"])
	return root
}

func sliceRouteCommand(r sliceRoute) *Command {
	cmd := &Command{Name: r.action, Short: r.short, Args: r.args}
	if r.args != "" {
		cmd.MinArgs, cmd.MaxArgs = 1, 1
	}
	cmd.Flags = func(f *flagSet) {
		for _, q := range r.query {
			f.String(q, "", "Filter or page: "+q)
		}
		if r.action == "list" && r.group == "" {
			f.Var(new(sliceList), "label", "Only slices with this label, key=value (repeatable; every label must match)")
			f.Bool("include-deleted", false, "Also list deleted slices")
		}
		if r.destructive {
			confirmFlag(f, "Confirm this destructive action")
		}
		if r.method != "GET" {
			f.String("idempotency-key", "", "Reuse on retries")
		}
	}
	cmd.Run = func(c *Ctx) error {
		if r.destructive {
			if err := needConfirm(c, "delete this "+firstNonEmpty(map[string]string{"volumes": "volume and its data", "images": "image", "workspaces": "workspace"}[r.group], "slice and wipe its disk")); err != nil {
				return err
			}
		}
		cl, err := c.apps()
		if err != nil {
			return err
		}
		path := r.path
		if r.args != "" {
			id := c.Arg(0)
			switch r.group {
			case "":
				if id, err = resolveSlice(cl, id); err != nil {
					return err
				}
			case "volumes":
				if id, err = resolveSliceVolume(cl, id); err != nil {
					return err
				}
			}
			path = fmt.Sprintf(r.path, pe(id))
		}
		q := url.Values{}
		for _, name := range r.query {
			if v := c.String(name); v != "" {
				q.Set(name, v)
			}
		}
		if r.action == "list" && r.group == "" {
			labels, err := sliceKeyValues("label", *c.fs.Lookup("label").Value.(*sliceList))
			if err != nil {
				return err
			}
			for k, v := range labels {
				q.Set("labels["+k+"]", v)
			}
			if c.Bool("include-deleted") {
				q.Set("include_deleted", "true")
			}
		}
		req := Req{Method: r.method, Path: path, Query: q}
		if r.method != "GET" {
			req.Headers = map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}
			req.Idempotent = true
		}
		resp, err := cl.Do(req)
		if err != nil {
			return err
		}
		if c.JSON {
			return printJSON(c, resp.Data)
		}
		sliceText(c, resp.Data, r.columns)
		if r.action == "sizes" && r.group == "" {
			// The team minimum is part of the price: a size's price is not the least a team can pay.
			if note := str(resp.Data, "pricing_note"); note != "" {
				fmt.Fprintln(c.Env.Stdout, "\n"+note)
			}
		}
		if r.action == "list" && r.group == "" {
			if n := str(resp.Data, "next_cursor"); n != "" {
				c.Info("More slices: repeat with --cursor %s", n)
			}
		}
		if r.action == "list" && r.group == "workspaces" {
			if n := str(resp.Data, "next_cursor"); n != "" {
				c.Info("More workspaces: repeat with --cursor %s", n)
			}
		}
		return nil
	}
	return cmd
}

// sliceText prints a list as a table (when columns are known) and one object as key/value lines.
func sliceText(c *Ctx, d any, columns []string) {
	if rows := list(d); rows != nil {
		if len(columns) == 0 {
			for _, r := range rows {
				sliceText(c, r, nil)
			}
			return
		}
		out := make([][]string, 0, len(rows))
		for _, r := range rows {
			row := make([]string, len(columns))
			for i, col := range columns {
				row[i] = str(r, col)
			}
			out = append(out, row)
		}
		table(c, columns, out)
		return
	}
	kv(c, "ID", str(d, "id"), "Name", str(d, "name"), "State", str(d, "state"), "Status", str(d, "status"), "Workspace", str(d, "workspace"), "Class", str(d, "class"), "Size", str(d, "size"),
		"Durable", str(d, "durable"), "vCPU", str(d, "vcpu"), "RAM MiB", str(d, "ram_mib"), "Disk GB", str(d, "disk_gb"), "Image", str(d, "image"), "Image ref", str(d, "image_ref"),
		"Fast writes", str(d, "fast_writes"), "Fast writes note", str(d, "fast_writes_note"), "Digest", str(d, "digest"), "Size GB", str(d, "size_gb"), "Attached to", str(d, "attached_to"), "Created", str(d, "created_at"), "Started", str(d, "started_at"),
		"Expires", str(d, "expires_at"), "Egress capped until", str(d, "egress_capped_until"), "Ended", str(d, "ended_at"), "Error", str(d, "error"), "Price per month", slicePrice(field(d, "price.monthly_price")), "Price per hour", slicePrice(field(d, "price.hourly_price")))
	if r := str(d, "exit.reason"); r != "" {
		// exit_code is absent when the command's own timeout ran out: say the reason alone then
		code := ""
		if cd := str(d, "exit.exit_code"); cd != "" {
			code = " (code " + cd + ")"
		}
		kv(c, "Exit", r+code+" at "+str(d, "exit.at"))
	}
	if str(d, "charged_usd") != "" {
		kv(c, "Charged", "$"+str(d, "charged_usd")+" so far ("+str(d, "charged_micros")+" micros)")
	}
	if str(d, "abuse.case_id") != "" {
		kv(c, "Abuse notice", str(d, "abuse.state")+", "+firstNonEmpty(str(d, "abuse.action"), "no action yet")+", deadline "+str(d, "abuse.deadline")+" (hostwolf apps abuse ack "+str(d, "abuse.case_id")+")")
	}
	if str(d, "state") == "deleted" && str(d, "ended_at") != "" {
		kv(c, "Deleted at", str(d, "ended_at")+" (kept for 35 days, then not found)")
	}
	for _, e := range list(field(d, "endpoints")) {
		kv(c, "Endpoint", str(e, "url"), "Route token", firstNonEmpty(str(e, "route_token"), str(e, "access_token")))
	}
	for _, v := range list(field(d, "volumes")) {
		kv(c, "Volume", str(v, "id")+" at "+str(v, "path"))
	}
}

// sliceMinimumText says the team minimum in plain words ("" when the API did not send it).
func sliceMinimumText(sz map[string]any) string {
	if applies, ok := sz["minimum_applies"].(bool); ok && !applies {
		return "" // the cheapest size already costs more than the minimum: the line would say nothing
	}
	v, err := strconv.ParseFloat(str(sz, "team_minimum_monthly"), 64)
	if err != nil {
		return ""
	}
	monthly := fmt.Sprintf("%.2f", v)
	return fmt.Sprintf("while you have any slice running you pay at least $%s a month (prorated by the hour); more slices share that minimum", monthly)
}

func slicePrice(v any) string {
	if v == nil {
		return ""
	}
	return "$" + fmt.Sprint(v)
}

// resolveSlice accepts a slice id or a name (a name used twice is refused).
func resolveSlice(cl *Client, ref string) (string, error) {
	return resolveSliceObject(cl, ref, "/hostwolf/slices", "slc_", "slice")
}

func resolveSliceVolume(cl *Client, ref string) (string, error) {
	return resolveSliceObject(cl, ref, "/hostwolf/slice-volumes", "slv_", "volume")
}

func resolveSliceObject(cl *Client, ref, listPath, prefix, noun string) (string, error) {
	if strings.HasPrefix(ref, prefix) {
		return ref, nil
	}
	// Every page of every workspace: a slice outside "default" is found, and a name used twice is seen.
	workspaces := []string{""}
	if noun == "slice" {
		if d, err := cl.Get("/hostwolf/slices/workspaces", nil); err == nil {
			var names []string
			for _, w := range list(d) {
				names = append(names, str(w, "workspace"))
			}
			if len(names) > 0 {
				workspaces = names
			}
		} else if !isNotFound(err) {
			return "", err
		}
	}
	var ids []string
	for _, w := range workspaces {
		q := url.Values{}
		if w != "" {
			q.Set("workspace", w)
		}
		for {
			d, err := cl.Get(listPath, q)
			if err != nil {
				return "", err
			}
			for _, s := range list(d) {
				if str(s, "name") == ref {
					ids = append(ids, str(s, "id"))
				}
			}
			next := str(d, "next_cursor")
			if next == "" || next == q.Get("cursor") {
				break
			}
			q.Set("cursor", next)
		}
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	if len(ids) > 1 {
		return "", usagef("%s name %q is ambiguous; use an id: %s", noun, ref, strings.Join(ids, ", "))
	}
	return "", &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("No %s called %q.", noun, ref)}
}

// sliceKeyValues turns repeated key=value flags into a map.
func sliceKeyValues(flag string, vals []string) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range vals {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, usagef("--%s needs key=value, got %q", flag, v)
		}
		out[k] = val
	}
	return out, nil
}

func sliceSizePrice(cl *Client, size string) (map[string]any, error) {
	d, err := cl.Get("/hostwolf/slices/sizes", nil)
	if err != nil {
		return nil, err
	}
	size = strings.TrimSpace(size)
	for _, s := range list(d) {
		if str(s, "id") == size || sliceSizeAPI[str(s, "id")] == size {
			m, _ := s.(map[string]any)
			// The team minimum travels with the size: the price review shows it.
			out := map[string]any{}
			for k, v := range m {
				out[k] = v
			}
			if top, ok := d.(map[string]any); ok {
				for _, k := range []string{"team_minimum_monthly", "team_minimum_hourly", "minimum_applies"} {
					if v, ok := top[k]; ok {
						out[k] = v
					}
				}
			}
			return out, nil
		}
	}
	var names []string
	for _, s := range list(d) {
		names = append(names, str(s, "id"))
	}
	return nil, usagef("--size must be one of: %s", strings.Join(names, ", "))
}

func sliceCreateCmd() *Command {
	return &Command{Name: "create", Short: "Start a slice (shows the price; --confirm to go ahead)", MaxArgs: 0,
		Long: `Starts a slice and bills it by the hour until you delete it. Without --confirm nothing is created and the
price is shown. The first start can take a few minutes while a machine is made ready: the command waits
(--wait seconds, 0 to return at once) and repeats the request safely with the same idempotency key.`,
		Examples: []string{"hostwolf apps slices create --size small --image python312 --name build-box --confirm", "hostwolf apps slices create --size medium --image node22 --volume slv_abc:/workspace/data --expose 8080 --confirm"},
		Flags: func(f *flagSet) {
			f.String("size", "", "Size: small, compact, medium, large or xlarge (or 0.5x512, 1x512, 1x1024, 2x2048, 2x4096); see 'slices sizes'")
			f.String("image", "", "Image: a catalog name or the id of one of your own (see 'slices images')")
			f.String("name", "", "Name")
			f.String("cmd", "", "Command to run (a shell line; the image's own when left out)")
			f.Var(new(sliceList), "env", "Environment variable KEY=VALUE (repeatable)")
			f.Var(new(sliceList), "label", "Label key=value (repeatable)")
			f.Var(new(sliceList), "volume", "Attach a volume as <volume-id>:<absolute path> (repeatable)")
			f.Var(new(sliceList), "expose", "Publish a port over HTTPS (repeatable)")
			f.String("workspace", "", "Workspace (to split a team into separate groups of slices; default 'default')")
			f.String("class", "", "Pool: standard (default), free, trusted or build, as far as your team was granted")
			f.Bool("no-durable", false, "A short-lived slice that ends after --timeout (needs --timeout)")
			f.Int("timeout", 0, "Seconds until a short-lived slice ends")
			f.Int("idle-timeout", 0, "End the slice after this many seconds without a command or request")
			f.Int("orphan-after", 0, "End the slice this many seconds after your last request went away")
			f.Int("retain", 0, "Keep logs and files readable this many seconds after it ended")
			f.String("cwd", "", "Working directory of the command")
			f.String("egress", "", "Outbound network: off (default), allowlist or internet, as far as your team was granted")
			f.Var(new(sliceList), "egress-host", "Host allowed with --egress allowlist (repeatable)")
			f.Int("max-wait", 0, "Seconds the API may wait for a machine before it answers 'starting'")
			f.Int("wait", 600, "Seconds to wait while a machine is being started (0 returns at once)")
			f.String("idempotency-key", "", "Reuse on retries so one change never runs twice")
			f.String("max-price", "", maxPriceHelp)
			confirmFlag(f, "Create the slice at the shown price")
		},
		Run: runSliceCreate}
}

func runSliceCreate(c *Ctx) error {
	size, image := c.String("size"), c.String("image")
	if size == "" || image == "" {
		return usagef("--size and --image are required")
	}
	body := map[string]any{"size": size, "image": image}
	if v := c.String("name"); v != "" {
		body["name"] = v
	}
	for flag, key := range map[string]string{"workspace": "workspace", "class": "class", "cwd": "cwd"} {
		if v := c.String(flag); v != "" {
			body[key] = v
		}
	}
	for flag, key := range map[string]string{"timeout": "timeout_s", "idle-timeout": "idle_timeout_s", "orphan-after": "orphan_after_s", "retain": "retain_s"} {
		if c.IsSet(flag) {
			if c.Int(flag) < 1 {
				return usagef("--%s must be 1 or more", flag)
			}
			body[key] = c.Int(flag)
		}
	}
	if c.IsSet("max-wait") {
		body["max_wait_ms"] = c.Int("max-wait") * 1000
	}
	if c.Bool("no-durable") {
		if !c.IsSet("timeout") {
			return usagef("--no-durable needs --timeout")
		}
		body["durable"] = false
	}
	if m := c.String("egress"); m != "" || len(*c.fs.Lookup("egress-host").Value.(*sliceList)) > 0 {
		if m != "off" && m != "allowlist" && m != "internet" {
			return usagef("--egress must be off, allowlist or internet")
		}
		eg := map[string]any{"mode": m}
		if hosts := *c.fs.Lookup("egress-host").Value.(*sliceList); len(hosts) > 0 {
			eg["hosts"] = []string(hosts)
		}
		body["egress"] = eg
	}
	if v := c.String("cmd"); v != "" {
		body["cmd"] = []string{"sh", "-c", v}
	}
	for _, k := range []string{"env", "label"} {
		m, err := sliceKeyValues(k, *c.fs.Lookup(k).Value.(*sliceList))
		if err != nil {
			return err
		}
		if len(m) > 0 {
			body[map[string]string{"env": "env", "label": "labels"}[k]] = m
		}
	}
	var vols []map[string]string
	for _, v := range *c.fs.Lookup("volume").Value.(*sliceList) {
		id, path, ok := strings.Cut(v, ":")
		if !ok || id == "" || !strings.HasPrefix(path, "/") {
			return usagef("--volume needs <volume-id>:<absolute path>, got %q", v)
		}
		vols = append(vols, map[string]string{"id": id, "path": path})
	}
	if len(vols) > 0 {
		body["volumes"] = vols
	}
	var ports []map[string]int
	for _, v := range *c.fs.Lookup("expose").Value.(*sliceList) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return usagef("--expose needs a port from 1 to 65535, got %q", v)
		}
		ports = append(ports, map[string]int{"port": n})
	}
	if len(ports) > 0 {
		body["expose"] = ports
	}
	if c.Int("wait") < 0 {
		return usagef("--wait must be 0 or more")
	}
	cl, err := c.apps()
	if err != nil {
		return err
	}
	sz, err := sliceSizePrice(cl, size)
	if err != nil {
		return err
	}
	monthly, hourly := str(sz, "price_monthly"), str(sz, "price_hourly")
	if !c.Bool("confirm") {
		if c.JSON {
			if err := printJSON(c, map[string]any{"created": false, "confirm_required": true, "size": size, "image": image, "price_monthly": sz["price_monthly"], "price_hourly": sz["price_hourly"],
				"team_minimum_monthly": sz["team_minimum_monthly"], "team_minimum_hourly": sz["team_minimum_hourly"]}); err != nil {
				return err
			}
		} else {
			kv(c, "  Size", fmt.Sprintf("%s (%s vCPU, %s MiB RAM, %s GB disk)", size, str(sz, "vcpu"), str(sz, "ram_mib"), str(sz, "disk_gb")), "  Image", image,
				"  Price", fmt.Sprintf("$%s a month, billed by the hour ($%s an hour) until you delete it; %s", monthly, hourly, slicePricingNote),
				"  Minimum", sliceMinimumText(sz))
		}
		return &ExitError{Code: exitConfirm, Msg: "Not done: this would start the slice and start billing it.\nRun the same command again with --confirm to go ahead."}
	}
	body["confirm"] = true
	body["expected_monthly_price"] = sz["price_monthly"]
	if err := applyMaxPrice(c, body); err != nil {
		return err
	}
	r, err := slicePostStarting(c, cl, "/hostwolf/slices", body, "slice", "The slice is starting: a machine is being made ready, which can take a few minutes.")
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, r.Data)
	}
	sliceText(c, r.Data, nil)
	c.Info("Billed by the hour until you delete it: hostwolf apps slices delete %s --confirm", str(r.Data, "id"))
	return nil
}

// slicePostStarting POSTs with ONE idempotency key for every attempt (the --idempotency-key given, else a new one made here) and, while
// the API answers `starting` (a machine is being bought: slice create, build, image import), waits retry_after_s and repeats the same
// request until --wait seconds have passed. A retry can therefore never start a second slice, build or import. Past the deadline (or
// with --wait 0) it ends with the "not a failure" message that names the key; any other error is returned as it is.
func slicePostStarting(c *Ctx, cl *Client, path string, body any, what, starting string) (*Resp, error) {
	key := firstNonEmpty(c.String("idempotency-key"), newUUID())
	wait := c.Int("wait")
	if wait < 0 {
		return nil, usagef("--wait must be 0 or more")
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		r, err := cl.Do(Req{Method: "POST", Path: path, Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != "starting" {
			return r, err
		}
		secs := ae.RetryAfter
		if v := field(ae.Body, "retry_after_s"); v != nil {
			if n, e := strconv.Atoi(fmt.Sprint(v)); e == nil {
				secs = n
			}
		}
		if secs < 2 {
			secs = 5
		}
		if wait == 0 || time.Now().Add(time.Duration(secs)*time.Second).After(deadline) {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("%s This is not a failure.\nRepeat the command with --idempotency-key %s to pick it up.", starting, key)}
		}
		c.Info("Starting a machine for the %s, checking again in %d seconds…", what, secs)
		cl.Sleep(time.Duration(secs) * time.Second)
	}
}

func sliceVolumeCreateCmd() *Command {
	return &Command{Name: "create", Short: "Create a persistent volume (shows the price; --confirm to go ahead)", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.String("name", "", "Name")
			f.Int("size-gb", 0, "Size in GB, 1 to 500")
			f.Bool("fast-writes", false, "Files written in the last few seconds can be lost if the server crashes; best for build caches and dependencies.")
			f.String("idempotency-key", "", "Reuse on retries so one change never runs twice")
			confirmFlag(f, "Create the volume at the shown price")
		},
		Run: func(c *Ctx) error {
			n := c.Int("size-gb")
			if n < 1 || n > 500 {
				return usagef("--size-gb must be between 1 and 500")
			}
			body := map[string]any{"size_gb": n}
			if c.IsSet("fast-writes") {
				body["fast_writes"] = c.Bool("fast-writes")
			}
			if v := c.String("name"); v != "" {
				body["name"] = v
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			key := firstNonEmpty(c.String("idempotency-key"), newUUID())
			if !c.Bool("confirm") {
				// The API quotes the price and creates nothing without confirm.
				_, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/slice-volumes", Body: body, Headers: map[string]string{"Idempotency-Key": key}})
				var ae *APIError
				if errors.As(err, &ae) && ae.ConfirmRequired {
					if c.JSON {
						if e := printJSON(c, map[string]any{"created": false, "confirm_required": true, "quote": ae.Quote}); e != nil {
							return e
						}
					} else {
						kv(c, "  Size", fmt.Sprintf("%d GB", n), "  Price", fmt.Sprintf("$%s a month, billed by the hour until you delete it; %s", str(ae.Quote, "monthly_price"), slicePricingNote))
					}
					return &ExitError{Code: exitConfirm, Msg: "Not done: this would create the volume and start billing it.\nRun the same command again with --confirm to go ahead."}
				}
				if err != nil {
					return err
				}
				return fmt.Errorf("the API created the volume without --confirm; check 'slices volumes list'")
			}
			body["confirm"] = true
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/slice-volumes", Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			return nil
		}}
}

// sliceRestartCmd restarts a slice on a fresh disk (POST /hostwolf/slices/{id}/restart): volumes are kept, the slice's own disk is wiped.
func sliceRestartCmd() *Command {
	return &Command{Name: "restart", Short: "Restart a slice on a fresh disk (volumes are kept; needs --confirm)", Args: "<slice>", MinArgs: 1, MaxArgs: 1,
		Long: `Restarts the slice with a fresh disk: everything on the slice's own disk (files, installs) is wiped; persistent
volumes are kept and attached again. A fast writes change on an attached volume applies with this restart.`,
		Examples: []string{"hostwolf apps slices restart box --confirm"},
		Flags: func(f *flagSet) {
			f.String("idempotency-key", "", "Reuse on retries")
			confirmFlag(f, "Restart the slice and wipe its own disk")
		},
		Run: func(c *Ctx) error {
			if err := needConfirm(c, "restart this slice and wipe its own disk (persistent volumes are kept)"); err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/slices/" + pe(id) + "/restart", Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			return nil
		}}
}

// sliceVolumeGrowCmd makes a volume bigger (PATCH /hostwolf/slice-volumes/{id} {size_gib}); it can only grow.
func sliceVolumeGrowCmd() *Command {
	return &Command{Name: "grow", Short: "Make a volume bigger (it can only grow; needs --confirm)", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
		Long: "Grows the volume in place, even while it is attached. The extra space is billed from now, the old size up to now. A smaller size is refused (nothing changes); so is a team without credit for it.",
		Flags: func(f *flagSet) {
			f.Int("size-gib", 0, "The new size in GiB, 1 to 500, at least the current size")
			f.String("idempotency-key", "", "Reuse on retries")
			confirmFlag(f, "Grow the volume and bill the extra space")
		},
		Run: func(c *Ctx) error {
			n := c.Int("size-gib")
			if n < 1 || n > 500 {
				return usagef("--size-gib must be between 1 and 500")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSliceVolume(cl, c.Arg(0))
			if err != nil {
				return err
			}
			key := firstNonEmpty(c.String("idempotency-key"), newUUID())
			body := map[string]any{"size_gib": n}
			if !c.Bool("confirm") {
				// confirm:false makes the API answer with the price of the extra space and change nothing.
				body["confirm"] = false
				_, err := cl.Do(Req{Method: "PATCH", Path: "/hostwolf/slice-volumes/" + pe(id), Body: body, Headers: map[string]string{"Idempotency-Key": key}})
				var ae *APIError
				if errors.As(err, &ae) && ae.ConfirmRequired {
					if c.JSON {
						if e := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "quote": ae.Quote}); e != nil {
							return e
						}
					} else {
						kv(c, "  New size", fmt.Sprintf("%d GB", n), "  Extra space", fmt.Sprintf("%s GB", str(ae.Quote, "size_gb")), "  Extra price", fmt.Sprintf("$%s a month, billed by the hour; %s", str(ae.Quote, "monthly_price"), slicePricingNote))
					}
					return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: this would grow this volume to %d GB and bill the extra space.\nRun the same command again with --confirm to go ahead.", n)}
				}
				if err != nil {
					return volumeGrowError(err)
				}
				return fmt.Errorf("the API answered without a quote; the volume was not changed (check 'slices volumes get')")
			}
			r, err := cl.Do(Req{Method: "PATCH", Path: "/hostwolf/slice-volumes/" + pe(id), Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return volumeGrowError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			return nil
		}}
}

func sliceVolumeUpdateCmd() *Command {
	return &Command{Name: "update", Short: "Change volume settings or grow it", Args: "<volume>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Int("size-gib", 0, "New size in GiB, 1 to 500; can only grow")
			f.Bool("fast-writes", false, "Files written in the last few seconds can be lost if the server crashes; best for build caches and dependencies.")
			f.String("idempotency-key", "", "Reuse on retries")
			confirmFlag(f, "Grow the volume and bill the extra space")
		},
		Run: func(c *Ctx) error {
			body := map[string]any{}
			if c.IsSet("size-gib") {
				n := c.Int("size-gib")
				if n < 1 || n > 500 {
					return usagef("--size-gib must be between 1 and 500")
				}
				if err := needConfirm(c, "grow this volume and bill the extra space"); err != nil {
					return err
				}
				body["size_gib"] = n
			}
			if c.IsSet("fast-writes") {
				body["fast_writes"] = c.Bool("fast-writes")
			}
			if len(body) == 0 {
				return usagef("provide --size-gib or --fast-writes")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSliceVolume(cl, c.Arg(0))
			if err != nil {
				return err
			}
			key := firstNonEmpty(c.String("idempotency-key"), newUUID())
			r, err := cl.Do(Req{Method: "PATCH", Path: "/hostwolf/slice-volumes/" + pe(id), Body: body, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				return volumeGrowError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			return nil
		}}
}

// volumeGrowError says a refused grow plainly: nothing was changed.
func volumeGrowError(err error) error {
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == "volume_shrink_refused" {
		cur, req := "", ""
		if m, ok := ae.Body.(map[string]any); ok {
			cur, req = fmt.Sprint(m["current_size_gib"]), fmt.Sprint(m["requested_size_gib"])
		}
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: a volume can only grow: it is %s GB and %s GB was asked for. Nothing was changed.", cur, req)}
	}
	return err
}
