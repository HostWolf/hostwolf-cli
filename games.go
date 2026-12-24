package main

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func gamesCmd() *Command {
	return &Command{
		Name: "games", Aliases: []string{"game"}, Short: "Hostwolf game servers: power, console, files, backups, databases and the store",
		Long: `Talks to the game panel API (panel.hostwolf.net) with your panel API key.
Servers can be named by their short id (e.g. 1a2b3c4d), uuid or name.`,
		Sub: []*Command{gamesServersCmd(), gamesFilesCmd(), gamesBackupsCmd(), gamesDatabasesCmd(), gamesStoreCmd()},
	}
}

func (c *Ctx) games() (*Client, error) { return c.client(productGames) }

func gsrv(id string) string { return "/servers/" + pe(id) }

// gamesList returns every server of the account, across pages.
func gamesList(cl *Client) ([]any, error) {
	var out []any
	for page := 1; page <= 50; page++ {
		d, err := cl.Get("", url.Values{"page": {fmt.Sprint(page)}, "per_page": {"100"}})
		if err != nil {
			return nil, err
		}
		out = append(out, list(unwrap(d))...)
		total, _ := num(d, "meta.pagination.total_pages")
		if float64(page) >= total {
			break
		}
	}
	return out, nil
}

func resolveGame(cl *Client, ref string) (any, error) {
	if looksLikeID(ref) {
		d, err := cl.Get(gsrv(ref), nil)
		if err == nil {
			return unwrap(d), nil
		}
		if !isNotFound(err) {
			return nil, err
		}
	}
	all, err := gamesList(cl)
	if err != nil {
		return nil, err
	}
	for _, s := range all {
		if str(s, "identifier") == ref || str(s, "uuid") == ref {
			return s, nil
		}
	}
	return pick(all, ref, "game server", "name", "external_id")
}

// serverID resolves the first argument to the panel's short identifier.
func (c *Ctx) gameServer(cl *Client) (string, any, error) {
	s, err := resolveGame(cl, c.Arg(0))
	if err != nil {
		return "", nil, err
	}
	return str(s, "identifier"), s, nil
}

func gamesServersCmd() *Command {
	powerCmd := func(signal, short string) *Command {
		return &Command{
			Name: signal, Short: short, Args: "<server>", MinArgs: 1, MaxArgs: 1,
			Flags: func(f *flagSet) {
				f.Bool("wait", false, "Wait until the server reaches the new state")
				f.String("timeout", "5m", "Longest wait with --wait")
			},
			Run: func(c *Ctx) error { return gamePower(c, signal) },
		}
	}
	return &Command{
		Name: "servers", Aliases: []string{"server"}, Short: "Game servers: list, status, power, console commands", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List your game servers", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					all, err := gamesList(cl)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, all)
					}
					var rows [][]string
					for _, s := range all {
						state := firstNonEmpty(str(s, "status"), "ready")
						if boolean(s, "is_suspended") {
							state = "suspended"
						} else if boolean(s, "is_installing") {
							state = "installing"
						}
						rows = append(rows, []string{str(s, "identifier"), str(s, "name"), str(s, "egg_name"), str(s, "region.name"), state,
							fmt.Sprintf("%s:%s", str(s, "sftp_details.ip"), str(s, "sftp_details.port"))})
					}
					table(c, []string{"ID", "NAME", "GAME", "REGION", "STATE", "SFTP"}, rows)
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one server", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					_, s, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, s)
					}
					mem, _ := num(s, "limits.memory")
					disk, _ := num(s, "limits.disk")
					kv(c, "ID", str(s, "identifier"), "UUID", str(s, "uuid"), "Name", str(s, "name"), "Game", str(s, "egg_name"), "Region", str(s, "region.name"),
						"Memory", fmt.Sprintf("%.0f MB", mem), "Disk", fmt.Sprintf("%.0f MB", disk), "CPU", str(s, "limits.cpu")+"%",
						"SFTP", fmt.Sprintf("%s:%s", str(s, "sftp_details.ip"), str(s, "sftp_details.port")), "Order", str(s, "external_id"),
						"Suspended", yesOnly(boolean(s, "is_suspended")), "Installing", yesOnly(boolean(s, "is_installing")))
					return nil
				},
			},
			{
				Name: "status", Aliases: []string{"resources", "stats"}, Short: "Live state and usage (CPU, memory, disk, network)", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, s, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					d, err := cl.Get(gsrv(id)+"/resources", nil)
					if err != nil {
						return err
					}
					d = unwrap(d)
					if c.JSON {
						return printJSON(c, d)
					}
					mem, _ := num(d, "resources.memory_bytes")
					disk, _ := num(d, "resources.disk_bytes")
					rx, _ := num(d, "resources.network_rx_bytes")
					tx, _ := num(d, "resources.network_tx_bytes")
					up, _ := num(d, "resources.uptime")
					cpu, _ := num(d, "resources.cpu_absolute")
					kv(c, "Server", str(s, "name")+" ("+id+")", "State", str(d, "current_state"), "CPU", fmt.Sprintf("%.1f%%", cpu), "Memory", bytesHuman(mem),
						"Disk", bytesHuman(disk), "Network in/out", bytesHuman(rx)+" / "+bytesHuman(tx), "Uptime", (time.Duration(up) * time.Millisecond).Round(time.Second).String())
					return nil
				},
			},
			{
				Name: "power", Short: "Send a power signal: start, stop, restart or kill", Args: "<server> <start|stop|restart|kill>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("wait", false, "Wait until the server reaches the new state")
					f.String("timeout", "5m", "Longest wait with --wait")
				},
				Run: func(c *Ctx) error {
					sig := c.Arg(1)
					if sig != "start" && sig != "stop" && sig != "restart" && sig != "kill" {
						return usagef("the signal must be start, stop, restart or kill")
					}
					return gamePower(c, sig)
				},
			},
			powerCmd("start", "Start a server"),
			powerCmd("stop", "Stop a server"),
			powerCmd("restart", "Restart a server"),
			powerCmd("kill", "Kill a server's process at once (may lose unsaved data)"),
			{
				Name: "command", Aliases: []string{"console", "cmd", "send"}, Short: "Send a console command to a running server", Args: "<server> <command...>", MinArgs: 2, MaxArgs: -1,
				Examples: []string{"hostwolf games servers command my-server say Back in 5 minutes", "hostwolf games servers command my-server -- whitelist add -Steve"},
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					command := strings.Join(c.Args[1:], " ")
					if _, err := cl.Send("POST", gsrv(id)+"/command", map[string]any{"command": command}); err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "command": command, "sent": true})
					}
					c.Printf("Sent: %s\n", command)
					return nil
				},
			},
		},
	}
}

func gamePower(c *Ctx, signal string) error {
	cl, err := c.games()
	if err != nil {
		return err
	}
	id, s, err := c.gameServer(cl)
	if err != nil {
		return err
	}
	if _, err := cl.Send("POST", gsrv(id)+"/power", map[string]any{"signal": signal}); err != nil {
		return err
	}
	if !c.Bool("wait") {
		if c.JSON {
			return printJSON(c, map[string]any{"server": id, "signal": signal, "sent": true})
		}
		c.Printf("Sent %s to %s.\n", signal, str(s, "name"))
		return nil
	}
	want := map[string]string{"start": "running", "restart": "running", "stop": "offline", "kill": "offline"}[signal]
	limit, err := time.ParseDuration(c.String("timeout"))
	if err != nil {
		return usagef("--timeout must be a duration like 5m")
	}
	if !c.JSON {
		c.Info("Sent %s to %s; waiting for %s…", signal, str(s, "name"), want)
	}
	deadline := time.Now().Add(limit)
	last := ""
	if signal == "restart" {
		cl.Sleep(3 * time.Second)
	}
	for {
		d, err := cl.Get(gsrv(id)+"/resources", nil)
		if err == nil {
			last = str(unwrap(d), "current_state")
			if last == want {
				if c.JSON {
					return printJSON(c, map[string]any{"server": id, "signal": signal, "state": last})
				}
				c.Printf("%s is %s.\n", str(s, "name"), last)
				return nil
			}
		} else {
			var ae *APIError
			if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 409 && ae.Status != 429 {
				return err
			}
		}
		if time.Now().After(deadline) {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s did not reach %s in %s (last state: %s).", str(s, "name"), want, limit, firstNonEmpty(last, "unknown"))}
		}
		cl.Sleep(3 * time.Second)
	}
}

// ---- files ------------------------------------------------------------------------------

func absPath(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

func gamesFilesCmd() *Command {
	return &Command{
		Name: "files", Aliases: []string{"file", "fs"}, Short: "A server's files: list, upload, download", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List a directory", Args: "<server> [directory]", MinArgs: 1, MaxArgs: 2,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					dir := absPath(firstNonEmpty(c.Arg(1), "/"))
					d, err := cl.Get(gsrv(id)+"/files/list", url.Values{"directory": {dir}})
					if err != nil {
						return err
					}
					items := list(unwrap(d))
					if c.JSON {
						return printJSON(c, items)
					}
					sort.SliceStable(items, func(i, j int) bool {
						fi, fj := boolean(items[i], "is_file"), boolean(items[j], "is_file")
						if fi != fj {
							return !fi
						}
						return str(items[i], "name") < str(items[j], "name")
					})
					var rows [][]string
					for _, f := range items {
						name, size := str(f, "name"), ""
						if !boolean(f, "is_file") {
							name += "/"
						} else if n, ok := num(f, "size"); ok {
							size = bytesHuman(n)
						}
						rows = append(rows, []string{str(f, "mode"), size, str(f, "modified_at"), name})
					}
					table(c, []string{"MODE", "SIZE", "MODIFIED", "NAME"}, rows)
					return nil
				},
			},
			{
				Name: "upload", Aliases: []string{"put"}, Short: "Upload local files into a directory (overwrites same names)", Args: "<server> <local-file...>", MinArgs: 2, MaxArgs: -1,
				Examples: []string{"hostwolf games files upload my-server plugin.jar --dir /plugins", "hostwolf games files upload my-server world.zip"},
				Flags:    func(f *flagSet) { f.String("dir", "/", "Directory on the server") },
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					dir := absPath(c.String("dir"))
					var done []string
					for _, local := range c.Args[1:] {
						st, err := os.Stat(local)
						if err != nil {
							return err
						}
						if st.IsDir() {
							return fmt.Errorf("%s is a directory: zip it, upload the zip, then unpack it in the panel", local)
						}
						d, err := cl.Get(gsrv(id)+"/files/upload", nil)
						if err != nil {
							return err
						}
						signed := str(unwrap(d), "url")
						if signed == "" {
							return errors.New("the panel did not return an upload link")
						}
						u, err := url.Parse(signed)
						if err != nil {
							return err
						}
						q := u.Query()
						q.Set("directory", dir)
						u.RawQuery = q.Encode()
						if !c.JSON {
							c.Info("Uploading %s (%s) to %s…", filepath.Base(local), bytesHuman(float64(st.Size())), dir)
						}
						if err := uploadMultipart(u.String(), local); err != nil {
							return err
						}
						done = append(done, path.Join(dir, filepath.Base(local)))
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "uploaded": done})
					}
					for _, p := range done {
						c.Printf("Uploaded %s\n", p)
					}
					return nil
				},
			},
			{
				Name: "download", Aliases: []string{"get"}, Short: "Download a file from the server", Args: "<server> <remote-file> [local-path]", MinArgs: 2, MaxArgs: 3,
				Flags: func(f *flagSet) {
					f.String("o", "", "Local path (default: the file's name in this directory; - for stdout)")
				},
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					remote := absPath(c.Arg(1))
					local := firstNonEmpty(c.String("o"), c.Arg(2), path.Base(remote))
					d, err := cl.Get(gsrv(id)+"/files/download", url.Values{"file": {remote}})
					if err != nil {
						return err
					}
					signed := str(unwrap(d), "url")
					if signed == "" {
						return errors.New("the panel did not return a download link")
					}
					n, err := downloadTo(signed, local, c.Env.Stdout)
					if err != nil {
						return err
					}
					if local == "-" {
						return nil
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "file": remote, "saved_to": local, "bytes": n})
					}
					c.Printf("Saved %s (%s) to %s\n", remote, bytesHuman(float64(n)), local)
					return nil
				},
			},
		},
	}
}

var transferClient = &http.Client{Timeout: 2 * time.Hour}

func uploadMultipart(target, local string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("files", filepath.Base(local))
		if err == nil {
			_, err = io.Copy(part, f)
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	req, err := http.NewRequest("POST", target, pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("User-Agent", userAgent)
	res, err := transferClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload failed: %s", redactQuery(err.Error()))
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return fmt.Errorf("upload failed: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func downloadTo(signed, local string, stdout io.Writer) (int64, error) {
	req, _ := http.NewRequest("GET", signed, nil)
	req.Header.Set("User-Agent", userAgent)
	res, err := transferClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download failed: %s", redactQuery(err.Error()))
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return 0, fmt.Errorf("download failed: HTTP %d", res.StatusCode)
	}
	if local == "-" {
		return io.Copy(stdout, res.Body)
	}
	tmp := local + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, res.Body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, os.Rename(tmp, local)
}

// redactQuery removes signed tokens from URLs in error text.
func redactQuery(s string) string {
	if i := strings.Index(s, "?"); i >= 0 {
		end := strings.IndexAny(s[i:], "\": ")
		if end < 0 {
			return s[:i] + "?…"
		}
		return s[:i] + "?…" + s[i+end:]
	}
	return s
}

// ---- backups ----------------------------------------------------------------------------

func gamesBackupsCmd() *Command {
	return &Command{
		Name: "backups", Aliases: []string{"backup"}, Short: "A server's backups: list, create, restore", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List backups", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					// Every page: the panel returns the oldest first and at most 50 a page.
					var items []any
					for page := 1; page <= 50; page++ {
						d, err := cl.Get(gsrv(id)+"/backups", url.Values{"page": {fmt.Sprint(page)}, "per_page": {"100"}})
						if err != nil {
							return err
						}
						items = append(items, list(unwrap(d))...)
						if total, _ := num(d, "meta.pagination.total_pages"); float64(page) >= total {
							break
						}
					}
					if c.JSON {
						return printJSON(c, items)
					}
					var rows [][]string
					for _, b := range items {
						state := "running"
						if str(b, "completed_at") != "" {
							state = "ok"
							if !boolean(b, "is_successful") {
								state = "failed"
							}
						}
						if boolean(b, "is_locked") {
							state += ", locked"
						}
						n, _ := num(b, "bytes")
						rows = append(rows, []string{str(b, "uuid"), str(b, "name"), bytesHuman(n), state, str(b, "created_at")})
					}
					table(c, []string{"BACKUP", "NAME", "SIZE", "STATE", "CREATED"}, rows)
					return nil
				},
			},
			{
				Name: "create", Short: "Start a backup", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) {
					f.String("name", "", "Backup name")
					f.String("ignore", "", "Files to leave out, one pattern per line or comma-separated")
					f.Bool("lock", false, "Lock it so it is never rotated out")
					f.Bool("wait", false, "Wait until it finishes")
				},
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					body := map[string]any{}
					if n := c.String("name"); n != "" {
						body["name"] = n
					}
					if ig := c.String("ignore"); ig != "" {
						body["ignored"] = strings.ReplaceAll(ig, ",", "\n")
					}
					if c.Bool("lock") {
						body["is_locked"] = true
					}
					d, err := cl.Send("POST", gsrv(id)+"/backups", body)
					if err != nil {
						return err
					}
					b := unwrap(d)
					if c.Bool("wait") {
						if !c.JSON {
							c.Info("Backup %s started; waiting…", str(b, "uuid"))
						}
						deadline := time.Now().Add(30 * time.Minute)
						for str(b, "completed_at") == "" {
							if time.Now().After(deadline) {
								return &ExitError{Code: exitError, Msg: "Error: the backup is still running after 30 minutes."}
							}
							cl.Sleep(3 * time.Second)
							x, err := cl.Get(gsrv(id)+"/backups/"+pe(str(b, "uuid")), nil)
							if err != nil {
								return err
							}
							b = unwrap(x)
						}
						if !boolean(b, "is_successful") {
							return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: backup %s failed.", str(b, "uuid"))}
						}
					}
					if c.JSON {
						return printJSON(c, b)
					}
					if str(b, "completed_at") != "" {
						n, _ := num(b, "bytes")
						c.Printf("Backup %s done (%s).\n", str(b, "uuid"), bytesHuman(n))
					} else {
						c.Printf("Backup %s started.\n", str(b, "uuid"))
					}
					return nil
				},
			},
			{
				Name: "restore", Short: "Restore a backup over the server's files; needs --confirm", Args: "<server> <backup>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("truncate", false, "Delete all files first")
					confirmFlag(f, "Overwrite the server's files with the backup")
				},
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, s, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					what := fmt.Sprintf("overwrite the files of %s with backup %s", str(s, "name"), c.Arg(1))
					if c.Bool("truncate") {
						what = fmt.Sprintf("delete every file of %s, then restore backup %s", str(s, "name"), c.Arg(1))
					}
					if err := needConfirm(c, what); err != nil {
						return err
					}
					if _, err := cl.Send("POST", gsrv(id)+"/backups/"+pe(c.Arg(1))+"/restore", map[string]any{"truncate": c.Bool("truncate")}); err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "backup": c.Arg(1), "restoring": true})
					}
					c.Printf("Restoring %s. The server is unavailable until it finishes.\n", c.Arg(1))
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm"}, Short: "Delete a backup; needs --confirm", Args: "<server> <backup>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) { confirmFlag(f, "Really delete it") },
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					if err := needConfirm(c, "delete backup "+c.Arg(1)); err != nil {
						return err
					}
					if _, err := cl.Send("DELETE", gsrv(id)+"/backups/"+pe(c.Arg(1)), nil); err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "backup": c.Arg(1), "deleted": true})
					}
					c.Printf("Deleted backup %s.\n", c.Arg(1))
					return nil
				},
			},
		},
	}
}

// ---- databases --------------------------------------------------------------------------

func gamesDatabasesCmd() *Command {
	return &Command{
		Name: "databases", Aliases: []string{"database", "db", "dbs"}, Short: "MySQL databases on a server's node: list, create, delete", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List databases (password hidden unless --show-password)", Args: "<server>", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) { f.Bool("show-password", false, "Include the passwords") },
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					q := url.Values{}
					if c.Bool("show-password") {
						q.Set("include", "password")
					}
					d, err := cl.Get(gsrv(id)+"/databases", q)
					if err != nil {
						return err
					}
					items := list(unwrap(d))
					if !c.Bool("show-password") {
						for _, x := range items {
							stripPassword(x)
						}
					}
					if c.JSON {
						return printJSON(c, items)
					}
					var rows [][]string
					for _, x := range items {
						row := []string{str(x, "id"), str(x, "name"), str(x, "username"), fmt.Sprintf("%s:%s", str(x, "host.address"), str(x, "host.port"))}
						if c.Bool("show-password") {
							row = append(row, firstNonEmpty(str(x, "relationships.password.password"), str(x, "password.password"), str(x, "password")))
						}
						rows = append(rows, row)
					}
					headers := []string{"ID", "NAME", "USER", "ADDRESS"}
					if c.Bool("show-password") {
						headers = append(headers, "PASSWORD")
					}
					table(c, headers, rows)
					return nil
				},
			},
			{
				Name: "create", Short: "Create a database (the first one starts the node's database service, about 40 s)", Args: "<server> <name>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.String("remote-ips", "", "Comma-separated public IPv4 addresses allowed to connect from outside")
					f.Bool("show-password", false, "Print the new password")
					f.String("timeout", "3m", "Longest wait for a new database service")
				},
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					name := c.Arg(1)
					body := map[string]any{"database": name}
					if ips := c.String("remote-ips"); ips != "" {
						var list []string
						for _, ip := range strings.Split(ips, ",") {
							if ip = strings.TrimSpace(ip); ip != "" {
								list = append(list, ip)
							}
						}
						body["remote_ips"] = list
					}
					r, err := cl.Do(Req{Method: "POST", Path: gsrv(id) + "/databases", Body: body})
					if err != nil {
						return err
					}
					var db any
					if r.Status == 202 {
						if !c.JSON {
							c.Info("Starting the database service on this server's node (about 40 s)…")
						}
						limit, err := time.ParseDuration(c.String("timeout"))
						if err != nil {
							return usagef("--timeout must be a duration like 3m")
						}
						if db, err = waitGameDB(cl, id, name, limit); err != nil {
							return err
						}
					} else {
						db = unwrap(r.Data)
					}
					pw := firstNonEmpty(str(db, "relationships.password.password"), str(db, "password.password"))
					if !c.Bool("show-password") {
						stripPassword(db)
					}
					if c.JSON {
						return printJSON(c, db)
					}
					c.Printf("Database %s created (user %s, %s:%s).\n", str(db, "name"), str(db, "username"), str(db, "host.address"), str(db, "host.port"))
					if c.Bool("show-password") && pw != "" {
						c.Printf("Password: %s\n", pw)
					} else {
						c.Info("Password hidden; see it with: hostwolf games databases list %s --show-password", id)
					}
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm"}, Short: "Delete a database and its data; needs --confirm", Args: "<server> <database-id>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) { confirmFlag(f, "Really delete it and its data") },
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					id, _, err := c.gameServer(cl)
					if err != nil {
						return err
					}
					if err := needConfirm(c, "delete database "+c.Arg(1)+" and all its data"); err != nil {
						return err
					}
					if _, err := cl.Send("DELETE", gsrv(id)+"/databases/"+pe(c.Arg(1)), nil); err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, map[string]any{"server": id, "database": c.Arg(1), "deleted": true})
					}
					c.Printf("Deleted database %s.\n", c.Arg(1))
					return nil
				},
			},
		},
	}
}

func dbNameMatches(full, asked string) bool {
	if full == asked {
		return true
	}
	short := full
	if i := strings.Index(full, "_"); i > 1 && full[0] == 's' {
		short = full[i+1:]
	}
	return short == asked || (len(full) == 48 && short != "" && strings.HasPrefix(asked, short))
}

func waitGameDB(cl *Client, id, name string, limit time.Duration) (any, error) {
	deadline := time.Now().Add(limit)
	for first := true; ; first = false {
		d, err := cl.Get(gsrv(id)+"/databases", url.Values{"include": {"password"}})
		if err != nil {
			return nil, err
		}
		for _, x := range list(unwrap(d)) {
			if dbNameMatches(str(x, "name"), name) {
				return x, nil
			}
		}
		svc, err := cl.Get(gsrv(id)+"/databases/service", nil)
		if err != nil {
			return nil, err
		}
		status := str(unwrap(svc), "status")
		if status == "failed" {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the database service on this server could not start, so %q was not created. Try again in a few minutes.", name)}
		}
		if status == "none" && !first {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the database service started, but %q was not created (the database limit may be reached).", name)}
		}
		if time.Now().After(deadline) {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %q is not ready yet (service: %s). It may still appear: hostwolf games databases list %s", name, status, id)}
		}
		cl.Sleep(3 * time.Second)
	}
}

// ---- store (read-only) ------------------------------------------------------------------

func gamesStoreCmd() *Command {
	return &Command{
		Name: "store", Short: "Game server plans, prices and checkout links (the CLI never buys)",
		Sub: []*Command{
			{
				Name: "plans", Short: "Plan sizes and prices", Default: "list",
				Sub: []*Command{
					{
						Name: "list", Aliases: []string{"ls"}, Short: "List plan sizes with prices (per region with --region)", MaxArgs: 0,
						Flags: func(f *flagSet) {
							f.String("region", "", "Show the price in this region (see 'hostwolf games store regions')")
							f.String("game", "", "Mark the size recommended for this game")
						},
						Run: gamesPlans,
					},
				},
			},
			{
				Name: "games", Short: "Games you can order", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cat, err := storeCatalog(c)
					if err != nil {
						return err
					}
					groups := list(field(cat, "groups"))
					if c.JSON {
						return printJSON(c, groups)
					}
					var rows [][]string
					for _, g := range groups {
						variants := []string{}
						for _, v := range list(field(g, "variants")) {
							variants = append(variants, str(v, "key"))
						}
						rows = append(rows, []string{str(g, "key"), str(g, "name"), str(g, "recommended"), strings.Join(variants, ", ")})
					}
					table(c, []string{"GAME", "NAME", "RECOMMENDED", "VARIANTS"}, rows)
					return nil
				},
			},
			{
				Name: "regions", Short: "Regions you can order in", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cat, err := storeCatalog(c)
					if err != nil {
						return err
					}
					regions := list(field(cat, "regions"))
					if c.JSON {
						return printJSON(c, regions)
					}
					var rows [][]string
					for _, r := range regions {
						avail := "yes"
						if !boolean(r, "available") {
							avail = firstNonEmpty(str(r, "reason"), "no")
						}
						rows = append(rows, []string{str(r, "key"), str(r, "name"), str(r, "country"), str(r, "continent"), avail})
					}
					table(c, []string{"REGION", "NAME", "COUNTRY", "CONTINENT", "AVAILABLE"}, rows)
					return nil
				},
			},
			{
				Name: "buy", Aliases: []string{"order", "checkout"}, Short: "Print the store link for a game, size and region (you pay in the browser)", MaxArgs: 0,
				Examples: []string{"hostwolf games store buy --game paper --size 4g --region frankfurt --open"},
				Flags: func(f *flagSet) {
					f.String("game", "", "Game or variant key (see 'hostwolf games store games')")
					f.String("size", "", "Plan size key (see 'hostwolf games store plans')")
					f.String("region", "", "Region key (see 'hostwolf games store regions')")
					f.String("name", "", "Server name")
					f.Bool("open", false, "Open the link in your browser")
				},
				Run: func(c *Ctx) error {
					cat, err := storeCatalog(c)
					if err != nil {
						return err
					}
					q := url.Values{}
					game := c.String("game")
					if game != "" {
						if !storeHasGame(cat, game) {
							return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: no game %q. See 'hostwolf games store games'.", game)}
						}
						q.Set("game", game)
					}
					price := ""
					if size := c.String("size"); size != "" {
						sz := field(cat, "sizes."+size)
						if sz == nil {
							return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: no plan size %q. See 'hostwolf games store plans'.", size)}
						}
						q.Set("size", size)
						price = str(sz, "price")
						if r := c.String("region"); r != "" {
							if rp := field(sz, "regional."+r); rp != nil {
								price = str(rp, "price")
							}
						}
					}
					if r := c.String("region"); r != "" {
						q.Set("region", r)
					}
					if n := c.String("name"); n != "" {
						q.Set("server_name", n)
					}
					cl, _ := c.games()
					base := productGames.DefaultURL
					if cl != nil {
						base = cl.Base
					} else if v := c.Env.Getenv(productGames.URLEnv); v != "" {
						base = strings.TrimRight(v, "/")
					}
					link := base + "/store"
					if len(q) > 0 {
						link += "?" + q.Encode()
					}
					if c.JSON {
						return printJSON(c, map[string]any{"checkout_url": link, "price": price, "purchased": false})
					}
					if price != "" {
						c.Printf("Price: %s a month.\n", price)
					}
					c.Printf("Nothing was bought. Review and pay in the store:\n")
					openOrPrint(c, link)
					return nil
				},
			},
			{
				Name: "orders", Short: "Your pending, active and recent orders", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.games()
					if err != nil {
						return err
					}
					d, err := cl.Get("/store/orders", nil)
					if err != nil {
						return err
					}
					orders := list(field(d, "orders"))
					if c.JSON {
						return printJSON(c, orders)
					}
					var rows [][]string
					for _, o := range orders {
						rows = append(rows, []string{str(o, "external_id"), str(o, "name"), str(o, "game"), str(o, "size"), firstNonEmpty(str(o, "region_name"), str(o, "region")), str(o, "status"), str(o, "price_display")})
					}
					table(c, []string{"ORDER", "NAME", "GAME", "SIZE", "REGION", "STATUS", "PRICE"}, rows)
					return nil
				},
			},
		},
	}
}

// storeCatalog reads the catalog with the saved key, or anonymously when
// there is none (the catalog is public).
func storeCatalog(c *Ctx) (any, error) {
	cl, err := c.games()
	if err != nil {
		// The catalog is public: read it from the panel's site route.
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Code != exitAuth {
			return nil, err
		}
		public := *productGames
		public.Prefix = ""
		cl = newClient(&public, firstNonEmpty(c.Env.Getenv(productGames.URLEnv), productGames.DefaultURL), "")
	}
	return cl.Get("/store/catalog", nil)
}

func storeHasGame(cat any, key string) bool {
	for _, g := range list(field(cat, "groups")) {
		if str(g, "key") == key {
			return true
		}
		for _, v := range list(field(g, "variants")) {
			if str(v, "key") == key {
				return true
			}
		}
	}
	return false
}

func gamesPlans(c *Ctx) error {
	cat, err := storeCatalog(c)
	if err != nil {
		return err
	}
	sizes, _ := field(cat, "sizes").(map[string]any)
	if c.JSON {
		return printJSON(c, sizes)
	}
	region := c.String("region")
	recommended := ""
	if g := c.String("game"); g != "" {
		for _, grp := range list(field(cat, "groups")) {
			if str(grp, "key") == g {
				recommended = str(grp, "recommended")
			}
			for _, v := range list(field(grp, "variants")) {
				if str(v, "key") == g {
					recommended = firstNonEmpty(str(v, "min"), str(grp, "recommended"))
				}
			}
		}
	}
	keys := sortedKeys(sizes)
	sort.SliceStable(keys, func(i, j int) bool {
		a, _ := num(sizes[keys[i]], "ram")
		b, _ := num(sizes[keys[j]], "ram")
		return a < b
	})
	var rows [][]string
	for _, k := range keys {
		s := sizes[k]
		price, avail := str(s, "price"), ""
		if region != "" {
			rp := field(s, "regional."+region)
			if rp == nil {
				price, avail = "-", "not offered"
			} else {
				price = str(rp, "price")
				if !boolean(rp, "available") {
					avail = "sold out"
				}
			}
		}
		note := avail
		if k == recommended {
			note = strings.TrimSpace("recommended " + note)
		}
		// The box differs per region: show the regional specs, like the store and checkout.
		spec := s
		if region != "" {
			if rp := field(s, "regional."+region); rp != nil {
				spec = rp
			}
		}
		ram, ok := num(spec, "ram")
		if !ok {
			ram, _ = num(s, "ram")
		}
		disk, ok := num(spec, "disk")
		if !ok {
			disk, _ = num(s, "disk")
		}
		cpu := firstNonEmpty(str(spec, "cpu"), str(s, "cpu"))
		rows = append(rows, []string{k, str(s, "label"), cpu, fmt.Sprintf("%g GB", ram/1024), fmt.Sprintf("%g GB", disk), price, note})
	}
	table(c, []string{"SIZE", "PLAN", "VCPU", "RAM", "DISK", "PRICE/MO", ""}, rows)
	if region == "" {
		c.Info("Prices are the lowest across regions; add --region <key> for one region.")
	}
	return nil
}

func stripPassword(db any) {
	if m, ok := db.(map[string]any); ok {
		if rel, ok := m["relationships"].(map[string]any); ok {
			delete(rel, "password")
		}
		delete(m, "password")
	}
}
