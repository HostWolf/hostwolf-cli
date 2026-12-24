package main

import (
	"errors"
	"fmt"
	"strings"
)

type storageOrigins []string

func (s *storageOrigins) String() string     { return strings.Join(*s, ",") }
func (s *storageOrigins) Set(v string) error { *s = append(*s, v); return nil }

func appsStorageCmd() *Command {
	bucket := &Command{Name: "buckets", Short: "Manage S3 buckets", Default: "list"}
	keys := &Command{Name: "keys", Short: "Manage bucket access keys", Default: "list"}
	backups := &Command{Name: "backups", Short: "Back up and restore buckets on your servers (Small and Big buckets have none)", Default: "list",
		Long: "Backups and restore points exist for buckets on one of your own servers. Small and Big buckets have no backups: they keep earlier versions of files for 14 days instead (restore by reading the older version)."}
	for _, action := range []string{"list", "get", "create", "update", "delete"} {
		bucket.Sub = append(bucket.Sub, storageCommand("buckets", action))
	}
	bucket.Sub = append(bucket.Sub, storageTierCommands()...)
	for _, action := range []string{"list", "create", "rotate", "delete"} {
		keys.Sub = append(keys.Sub, storageCommand("keys", action))
	}
	for _, action := range []string{"list", "run", "restore"} {
		backups.Sub = append(backups.Sub, storageCommand("backups", action))
	}
	return &Command{Name: "storage", Short: "S3-compatible file storage (use path-style addressing)", Default: "info", Sub: []*Command{storageCommand("", "info"), bucket, keys, backups, storageCommand("", "connect"), storageUsageCmd()}}
}

// storageShort is the one-line help of a storage command (was "<action> file storage" for every command).
func storageShort(group, action string) string {
	shorts := map[string]string{
		"/info":           "Show your file storage: endpoints, servers and usage",
		"/connect":        "Save a bucket's endpoint and a new key on an app as S3_* variables",
		"buckets/list":    "List your buckets",
		"buckets/get":     "Show one bucket",
		"buckets/create":  "Create a Small or Big bucket (--tier), or a bucket on one of your servers (--server)",
		"buckets/update":  "Change a bucket's quota, public reads or CORS origins",
		"buckets/delete":  "Delete a bucket and its files; needs --confirm",
		"keys/list":       "List a bucket's access keys",
		"keys/create":     "Create an access key for a bucket (the secret is shown once)",
		"keys/rotate":     "Replace a key's secret (the new secret is shown once)",
		"keys/delete":     "Delete an access key",
		"backups/list":    "List a bucket's restore points",
		"backups/run":     "Back up a bucket now",
		"backups/restore": "Restore a bucket's backup into it or into a new bucket",
	}
	if s, ok := shorts[group+"/"+action]; ok {
		return s
	}
	return strings.ToUpper(action[:1]) + action[1:]
}

func storageCommand(group, action string) *Command {
	cmd := &Command{Name: action, Short: storageShort(group, action), MaxArgs: 1, Args: "<bucket>"}
	if action == "info" || (group == "buckets" && (action == "list" || action == "create")) || (group == "keys" && action == "create") {
		cmd.MaxArgs = 0
		cmd.Args = ""
	} else {
		cmd.MinArgs = 1
	}
	if group == "keys" && (action == "rotate" || action == "delete") {
		cmd.Args = "<key-id>"
	}
	cmd.Flags = func(f *flagSet) {
		f.String("idempotency-key", "", "Reuse on retries")
		if action == "delete" || action == "restore" {
			confirmFlag(f, "Confirm this destructive action")
		}
		if group == "buckets" && (action == "create" || action == "update") {
			f.Int("quota-gb", 0, "Quota in GB for a bucket on one of your servers (0 means unlimited); Small and Big buckets are sized with 'buckets size'")
			f.Bool("public-read", false, "Allow public reads (all bucket kinds, Small and Big too)")
			f.Var(new(storageOrigins), "cors-origin", "Allowed CORS origin (repeatable; all bucket kinds, Small and Big too)")
			if action == "create" {
				f.String("server", "", "Server name or uuid (a bucket on your own server)")
				f.String("name", "", "Bucket name")
				f.String("tier", "", "small or big: a Small (--size-gb) or Big bucket; costs money, needs --confirm")
				f.Int("size-gb", 0, "Small size in GB, 1 to 1000")
				confirmFlag(f, "Create the Small or Big bucket at the shown price")
			} else {
				confirmFlag(f, "Raise what a Small bucket is billed for")
				f.Bool("clear-cors", false, "Remove all CORS rules")
			}
		}
		if group == "keys" && action == "create" {
			f.String("bucket", "", "Bucket id or name")
			f.String("name", "", "Key name")
			f.String("permission", "read-write", "read-write or read-only")
		}
		if action == "restore" {
			f.String("point", "", "Restore point id")
			f.String("to", "new", "new or same")
			f.String("name", "", "New bucket name")
			f.String("server", "", "Target server name or uuid")
			f.Int("quota-gb", 0, "New bucket quota")
		}
		if action == "connect" {
			f.String("app", "", "App name or uuid")
			f.Bool("private", true, "Use the private endpoint when available (an app that hands links to browsers needs --private=false or S3_PUBLIC_ENDPOINT)")
			f.Bool("overwrite", false, "Replace existing app S3 variables")
			f.String("env-key-prefix", "", "Alternative environment variable prefix")
			f.String("permission", "read-write", "read-write or read-only")
		}
	}
	cmd.Run = func(c *Ctx) error { return runStorage(c, group, action) }
	return cmd
}

func resolveStorageBucket(cl *Client, ref string) (string, error) {
	if strings.HasPrefix(ref, "stb_") {
		return ref, nil
	}
	d, err := cl.Get("/hostwolf/storage/buckets", nil)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, b := range list(d) {
		if str(b, "name") == ref {
			ids = append(ids, str(b, "id"))
		}
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	if len(ids) > 1 {
		return "", usagef("bucket name %q is ambiguous; use an id: %s", ref, strings.Join(ids, ", "))
	}
	return "", &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("No bucket called %q.", ref)}
}

func runStorage(c *Ctx, group, action string) error {
	// Guard before authentication, resolution or any network request.
	if group == "buckets" && action == "create" && c.String("tier") != "" {
		return runTierCreate(c)
	}
	if action == "delete" || (action == "restore" && c.String("to") == "same") {
		if err := needConfirm(c, "delete or replace this storage resource"); err != nil {
			return err
		}
	}
	body := map[string]any{}
	method := "GET"
	path := "/hostwolf/storage"
	if action == "restore" {
		target := c.String("to")
		if target != "same" && target != "new" {
			return usagef("--to must be new or same")
		}
		if c.String("point") == "" {
			return usagef("--point is required")
		}
		if target == "new" && c.String("name") == "" {
			return usagef("--name is required for --to new")
		}
		body["point_id"] = c.String("point")
		body["target"] = target
		if target == "same" {
			body["confirm"] = true
		} else {
			body["name"] = c.String("name")
			if c.IsSet("quota-gb") {
				body["quota_gb"] = c.Int("quota-gb")
			}
		}
	}
	if (group == "keys" && action == "create") || action == "connect" {
		p := c.String("permission")
		if p != "read-only" && p != "read-write" {
			return usagef("--permission must be read-write or read-only")
		}
		body["permission"] = p
	}
	if group == "keys" && action == "create" {
		if c.String("bucket") == "" || c.String("name") == "" {
			return usagef("--bucket and --name are required")
		}
		body["name"] = c.String("name")
	}
	if group == "buckets" && action == "create" {
		if c.String("server") == "" || c.String("name") == "" {
			return usagef("--server and --name are required")
		}
		body["name"] = c.String("name")
	}
	if group == "buckets" && (action == "create" || action == "update") {
		if c.IsSet("quota-gb") {
			if c.Int("quota-gb") < 0 {
				return usagef("--quota-gb must be nonnegative")
			}
			body["quota_gb"] = c.Int("quota-gb")
		}
		if c.IsSet("public-read") {
			body["public_read"] = c.Bool("public-read")
		}
		origins := *c.fs.Lookup("cors-origin").Value.(*storageOrigins)
		clear := action == "update" && c.Bool("clear-cors")
		if clear && len(origins) > 0 {
			return usagef("--cors-origin and --clear-cors cannot be combined")
		}
		if clear {
			body["cors"] = []any{}
		} else if len(origins) > 0 {
			body["cors"] = []any{map[string]any{"allowed_origins": []string(origins), "allowed_methods": []string{"GET", "PUT", "POST", "DELETE", "HEAD"}, "allowed_headers": []string{"*"}}}
		}
		if action == "update" && len(body) == 0 {
			return usagef("provide --quota-gb, --public-read, --cors-origin or --clear-cors")
		}
	}
	if action == "connect" && c.String("app") == "" {
		return usagef("--app is required")
	}
	cl, err := c.apps()
	if err != nil {
		return err
	}
	if group == "buckets" {
		path += "/buckets"
		if action == "create" {
			s, e := resolvePurchased(cl, c.String("server"))
			if e != nil {
				return e
			}
			body["server_uuid"] = str(s, "uuid")
			method = "POST"
		} else if action != "list" {
			id, e := resolveStorageBucket(cl, c.Arg(0))
			if e != nil {
				return e
			}
			path += "/" + pe(id)
			if action == "update" {
				method = "PATCH"
				// A larger quota on a Small bucket is a larger bill, as with 'buckets size'.
				if c.IsSet("quota-gb") && !c.Bool("confirm") {
					d, err := cl.Get(path, nil)
					if err != nil {
						return err
					}
					if old, _ := num(d, "quota_gb"); str(d, "tier") == "small" && float64(c.Int("quota-gb")) > old {
						return needConfirm(c, fmt.Sprintf("raise the size this Small bucket is billed for to %d GB", c.Int("quota-gb")))
					}
				}
			}
			if action == "delete" {
				method = "DELETE"
				body["confirm"] = true
			}
		}
	}
	if group == "keys" {
		if action == "rotate" || action == "delete" {
			path += "/keys/" + pe(c.Arg(0))
			method = "DELETE"
			if action == "rotate" {
				path += "/rotate"
				method = "POST"
			}
		} else {
			ref := c.Arg(0)
			if action == "create" {
				ref = c.String("bucket")
				method = "POST"
			}
			id, e := resolveStorageBucket(cl, ref)
			if e != nil {
				return e
			}
			path += "/buckets/" + pe(id) + "/keys"
		}
	}
	if group == "backups" || action == "connect" {
		id, e := resolveStorageBucket(cl, c.Arg(0))
		if e != nil {
			return e
		}
		path += "/buckets/" + pe(id)
		switch action {
		case "list":
			path += "/restore-points"
		case "run":
			path += "/backups"
			method = "POST"
		case "restore":
			path += "/restore"
			method = "POST"
			if c.String("server") != "" {
				s, e := resolvePurchased(cl, c.String("server"))
				if e != nil {
					return e
				}
				body["server_uuid"] = str(s, "uuid")
			}
		case "connect":
			path += "/connect"
			method = "POST"
			app, e := resolveApp(cl, c.String("app"))
			if e != nil {
				return e
			}
			body["application_uuid"] = str(app, "uuid")
			body["private"] = c.Bool("private")
			body["overwrite"] = c.Bool("overwrite")
			if c.String("env-key-prefix") != "" {
				body["env_key_prefix"] = c.String("env-key-prefix")
			}
		}
	}
	var d any
	if method == "GET" {
		d, err = cl.Get(path, nil)
	} else {
		var r *Resp
		r, err = cl.Do(Req{Method: method, Path: path, Body: body, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
		if err == nil {
			d = r.Data
		}
	}
	if err != nil {
		if group == "backups" {
			var ae *APIError
			if errors.As(err, &ae) && ae.Code == "not_available_for_tier" {
				return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + strings.TrimSpace(ae.Message) + " Small and Big buckets have no backups or restore points to list, run or restore."}
			}
		}
		return err
	}
	if group == "keys" && (action == "create" || action == "rotate") {
		c.Info("This secret is shown once. Store it now.")
	}
	if c.JSON {
		return printJSON(c, d)
	}
	storageText(c, d)
	return nil
}

func storageText(c *Ctx, d any) {
	if rows := list(d); rows != nil {
		for _, r := range rows {
			storageText(c, r)
		}
		return
	}
	if str(d, "tier") != "" {
		kv(c, "Size", tierName(d), "Address", str(d, "bucket_url"))
		if r := field(d, "resize"); r != nil {
			kv(c, "Resize", resizeLine(r))
		}
	}
	kv(c, "ID", str(d, "id"), "Name", str(d, "name"), "City", str(d, "city"), "Server", str(d, "server_name"), "Status", str(d, "status"), "Endpoint", str(d, "endpoint"), "Private endpoint", str(d, "private_endpoint"), "Region", str(d, "region"), "Quota GB", str(d, "quota_gb"), "Public read", str(d, "public_read"), "Access key ID", str(d, "access_key_id"), "Secret access key", str(d, "secret_access_key"), "Permission", str(d, "permission"), "Kind", str(d, "kind"), "Created", str(d, "created_at"), "Objects", str(d, "objects"), "Bytes", str(d, "bytes"), "Message", str(d, "message"), "Endpoint address", str(d, "endpoint_scope"), "Note", str(d, "note"))
	if field(d, "endpoint") != nil || field(d, "region") != nil {
		c.Println("S3 addressing: path-style (forcePathStyle: true)")
	}
	for _, name := range []string{"servers", "instances"} {
		for _, r := range list(field(d, name)) {
			storageText(c, r)
		}
	}
	if field(d, "bucket") != nil {
		storageText(c, field(d, "bucket"))
	}
	if field(d, "operation") != nil {
		storageText(c, field(d, "operation"))
	}
}
