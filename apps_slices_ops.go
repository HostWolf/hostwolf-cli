package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// The work on slices: commands (sync and async), live output and logs, files, tickets, route tokens, images,
// builds, the event feed, usage and workspace limits. Routes: /hostwolf/slices/... (see the developer docs).

func sliceIdem(c *Ctx) map[string]string {
	return map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}
}

func idemFlag(f *flagSet) {
	f.String("idempotency-key", "", "Reuse on retries so one change never runs twice")
}

func sliceDo(c *Ctx, cl *Client, method, path string, q url.Values, body any) (*Resp, error) {
	r := Req{Method: method, Path: path, Query: q, Body: body}
	if method != "GET" {
		r.Headers, r.Idempotent = sliceIdem(c), true
	}
	return cl.Do(r)
}

func sliceStrings(c *Ctx, name string) []string {
	if f := c.fs.Lookup(name); f != nil {
		return []string(*f.Value.(*sliceList))
	}
	return nil
}

// ---- commands -----------------------------------------------------------------------------------

// sliceExecArgs builds the exec body from the shared flags.
func sliceExecBody(c *Ctx, cmd []string) (map[string]any, error) {
	body := map[string]any{"cmd": cmd}
	if v := c.String("cwd"); v != "" {
		body["cwd"] = v
	}
	if c.IsSet("timeout") {
		if t := c.Int("timeout"); t < 1 || t > 3600 {
			return nil, usagef("--timeout must be between 1 and 3600 seconds")
		}
		body["timeout_s"] = c.Int("timeout")
	}
	if c.IsSet("max-output") {
		if c.Int("max-output") < 1 {
			return nil, usagef("--max-output must be 1 or more")
		}
		body["max_output_bytes"] = c.Int("max-output")
	}
	env, err := sliceKeyValues("env", sliceStrings(c, "env"))
	if err != nil {
		return nil, err
	}
	if len(env) > 0 {
		body["env"] = env
	}
	if p := c.String("stdin-file"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, usagef("--stdin-file: %v", err)
		}
		if len(b) > 1<<20 {
			return nil, usagef("--stdin-file is over 1 MiB")
		}
		body["stdin"] = string(b)
	}
	return body, nil
}

func sliceExecFlags(f *flagSet) {
	f.String("cwd", "", "Working directory")
	f.Var(new(sliceList), "env", "Environment variable KEY=VALUE (repeatable)")
	f.Int("timeout", 0, "Timeout in seconds, 1 to 3600")
	f.Int("max-output", 0, "Keep at most this many bytes of output")
	f.String("stdin-file", "", "Send this file (up to 1 MiB) as standard input")
	idemFlag(f)
}

func sliceExecCmd() *Command {
	return &Command{Name: "exec", Short: "Run a command in a slice and print its output", Args: "<slice> -- <cmd> [args…]", MinArgs: 2, MaxArgs: -1,
		Long: `Runs the command directly (not through a shell; pass 'sh -c "…"' for shell syntax). The command is waited for:
the answer holds for up to about 30 seconds, then this command keeps polling until it ends (at most --timeout seconds).
With --async it returns the command's id at once; follow it with 'slices execs get|output|signal'.
Exits with 1 when the command fails; the exit code is shown.`,
		Examples: []string{"hostwolf apps slices exec build-box -- python3 --version", "hostwolf apps slices exec build-box --async --timeout 1800 -- sh -c './long-job.sh'"},
		Flags: func(f *flagSet) {
			sliceExecFlags(f)
			f.Bool("async", false, "Do not wait: print the command's id")
		},
		Run: func(c *Ctx) error {
			body, err := sliceExecBody(c, c.Args[1:])
			if err != nil {
				return err
			}
			async := c.Bool("async")
			if async {
				body["wait"] = false
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/slices/" + pe(id) + "/exec", Body: body, Headers: sliceIdem(c), Idempotent: true})
			if err != nil {
				return err
			}
			if async {
				return sliceExecPrint(c, r.Data, false)
			}
			if str(r.Data, "state") == "running" {
				limit := 3600
				if c.IsSet("timeout") {
					limit = c.Int("timeout")
				}
				if r.Data, err = sliceExecWait(cl, str(r.Data, "id"), time.Now().Add(time.Duration(limit+60)*time.Second)); err != nil {
					return err
				}
			}
			return sliceExecPrint(c, r.Data, true)
		}}
}

// sliceExecWait polls an exec (the API holds each poll for up to 25 seconds) until it has ended or the deadline passes.
func sliceExecWait(cl *Client, id string, deadline time.Time) (any, error) {
	for {
		r, err := cl.Do(Req{Method: "GET", Path: "/hostwolf/slices/execs/" + pe(id), Query: url.Values{"wait_ms": {"25000"}}})
		if err != nil {
			return nil, err
		}
		if str(r.Data, "state") != "running" {
			return r.Data, nil
		}
		if time.Now().After(deadline) {
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("The command is still running. Follow it with: hostwolf apps slices execs get %s", id)}
		}
		cl.Sleep(time.Second)
	}
}

// sliceExecPrint prints an exec: its output (when waited for) and its exit code as the process status.
func sliceExecPrint(c *Ctx, d any, output bool) error {
	if c.JSON {
		if err := printJSON(c, d); err != nil {
			return err
		}
	} else if !output {
		kv(c, "Exec", str(d, "id"), "State", str(d, "state"))
		c.Info("Follow it: hostwolf apps slices execs output %s --follow", str(d, "id"))
	} else {
		fmt.Fprint(c.Env.Stdout, str(d, "stdout"))
		fmt.Fprint(c.Env.Stderr, str(d, "stderr"))
		if boolean(d, "truncated") {
			c.Info("The output was cut at the size limit.")
		}
	}
	if !output || str(d, "state") == "running" {
		return nil
	}
	if r := str(d, "reason"); r != "" && r != "exit" {
		if r == "timeout" { // its own timeout_s ran out: no exit_code; 124 is the coreutils `timeout` status (apps run says the same)
			return &ExitError{Code: exitTimeout, Msg: "The command ran past its timeout and was ended."}
		}
		code := ""
		if cd := str(d, "exit_code"); cd != "" {
			code = " (exit code " + cd + ")"
		}
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("The command ended: %s%s.", r, code)}
	}
	if code, _ := strconv.Atoi(str(d, "exit_code")); code != 0 {
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("The command exited with code %d.", code)}
	}
	return nil
}

func sliceExecsCmd() *Command {
	start := &Command{Name: "start", Short: "Start a command without waiting; prints its id", Args: "<slice> -- <cmd> [args…]", MinArgs: 2, MaxArgs: -1,
		Flags: sliceExecFlags,
		Run: func(c *Ctx) error {
			body, err := sliceExecBody(c, c.Args[1:])
			if err != nil {
				return err
			}
			body["wait"] = false
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/slices/" + pe(id) + "/execs", Body: body, Headers: sliceIdem(c), Idempotent: true})
			if err != nil {
				return err
			}
			return sliceExecPrint(c, r.Data, false)
		}}
	get := &Command{Name: "get", Short: "Show a command: state, exit code and, once ended, its output", Args: "<exec>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Int("wait", 0, "Hold the answer up to this many seconds (at most 30) until it ends")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			q := url.Values{}
			if w := c.Int("wait"); w > 0 {
				if w > 30 {
					return usagef("--wait must be 30 or less")
				}
				q.Set("wait_ms", strconv.Itoa(w*1000))
			}
			r, err := cl.Do(Req{Method: "GET", Path: "/hostwolf/slices/execs/" + pe(c.Arg(0)), Query: q})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			kv(c, "Exec", str(r.Data, "id"), "State", str(r.Data, "state"), "Exit code", str(r.Data, "exit_code"), "Reason", str(r.Data, "reason"), "Duration ms", str(r.Data, "duration_ms"), "Truncated", str(r.Data, "truncated"))
			if out := str(r.Data, "stdout"); out != "" {
				c.Println("--- stdout ---")
				fmt.Fprint(c.Env.Stdout, out)
			}
			if out := str(r.Data, "stderr"); out != "" {
				c.Println("--- stderr ---")
				fmt.Fprint(c.Env.Stdout, out)
			}
			return nil
		}}
	output := &Command{Name: "output", Short: "Show a command's output as it is produced", Args: "<exec>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.String("since", "", "Only entries after this sequence number")
			f.Bool("follow", false, "Keep reading until the command ends")
		},
		Run: func(c *Ctx) error { return sliceFollowPages(c, "/hostwolf/slices/execs/"+pe(c.Arg(0))+"/output", nil) }}
	signal := &Command{Name: "signal", Short: "Send a signal to a running command", Args: "<exec>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.String("signal", "TERM", "TERM, KILL, INT or HUP")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			sig := strings.ToUpper(c.String("signal"))
			if sig != "TERM" && sig != "KILL" && sig != "INT" && sig != "HUP" {
				return usagef("--signal must be TERM, KILL, INT or HUP")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			r, err := sliceDo(c, cl, "POST", "/hostwolf/slices/execs/"+pe(c.Arg(0))+"/signal", nil, map[string]any{"signal": sig})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			kv(c, "Exec", str(r.Data, "id"), "Signal", str(r.Data, "signal"))
			return nil
		}}
	return &Command{Name: "execs", Short: "Commands started in slices: start, get, output, signal", Sub: []*Command{start, get, output, signal}}
}

// sliceFollowPages prints structured log pages {entries, next_seq, eof}; with --follow it keeps reading until eof.
// Entries of stderr go to standard error. In --json mode every page is one JSON document.
func sliceFollowPages(c *Ctx, path string, extra url.Values) error {
	cl, err := c.apps()
	if err != nil {
		return err
	}
	since := c.String("since")
	follow := c.Bool("follow")
	shown := 0 // bytes printed so far; one answer holds only about 1 MiB
	for {
		q := url.Values{}
		for k, v := range extra {
			q[k] = v
		}
		if since != "" {
			q.Set("since", since)
		}
		r, err := cl.Do(Req{Method: "GET", Path: path, Query: q})
		if err != nil {
			return err
		}
		if c.JSON {
			if err := printJSON(c, r.Data); err != nil {
				return err
			}
		} else {
			for _, e := range list(field(r.Data, "entries")) {
				b, err := base64.StdEncoding.DecodeString(str(e, "data_b64"))
				if err != nil {
					b = []byte(str(e, "data_b64"))
				}
				w := c.Env.Stdout
				if str(e, "stream") == "stderr" {
					w = c.Env.Stderr
				}
				_, _ = w.Write(b)
				shown += len(b)
			}
		}
		next := str(r.Data, "next_seq")
		// eof stays false while the slice runs: without --follow, a page with nothing in it ends the read.
		more := len(list(field(r.Data, "entries"))) > 0 && next != "" && next != since
		if !follow && !c.JSON && !boolean(r.Data, "eof") && more && shown < sliceLogsMax {
			since = next
			continue
		}
		if !follow || boolean(r.Data, "eof") {
			if boolean(r.Data, "truncated") && !c.JSON {
				c.Info("Older output was cut at the log size limit.")
			}
			if !follow && !boolean(r.Data, "eof") && more {
				fmt.Fprintf(c.Env.Stderr, "More may follow: repeat with --since %s (or use --follow)\n", next)
			}
			return nil
		}
		if next != "" {
			since = next
		}
		cl.Sleep(2 * time.Second)
	}
}

// sliceLogsMax is where `slices logs` without --follow stops reading further pages.
const sliceLogsMax = 8 << 20

func sliceLogsCmd() *Command {
	return &Command{Name: "logs", Short: "Show a slice's logs", Args: "<slice>", MinArgs: 1, MaxArgs: 1,
		Long: "Prints log entries (stderr goes to standard error), reading further pages up to about 8 MiB; --json gives one page. --follow keeps reading new entries until the slice's log ends; --since continues after a sequence number; --text prints the whole log as plain text.",
		Flags: func(f *flagSet) {
			f.String("since", "", "Only entries after this sequence number")
			f.Bool("follow", false, "Keep reading new entries until the log ends")
			f.Bool("text", false, "Print the whole log as plain text")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			path := "/hostwolf/slices/" + pe(id) + "/logs"
			if c.Bool("text") {
				r, err := cl.Do(Req{Method: "GET", Path: path, Query: url.Values{"format": {"text"}}})
				if err != nil {
					return err
				}
				_, err = c.Env.Stdout.Write(r.Raw)
				return err
			}
			return sliceFollowPages(c, path, nil)
		}}
}

// ---- files --------------------------------------------------------------------------------------

// sliceItems builds {path,url,sha256?}/{path,put_url} items from --item path=url flags or --items-file.
func sliceItems(c *Ctx, urlKey string) ([]map[string]string, error) {
	var items []map[string]string
	if p := c.String("items-file"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, usagef("--items-file: %v", err)
		}
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, usagef("--items-file must hold a JSON array of {path, %s} objects: %v", urlKey, err)
		}
	}
	sums, err := sliceKeyValues("sha256", sliceStrings(c, "sha256"))
	if err != nil {
		return nil, err
	}
	for _, v := range sliceStrings(c, "item") {
		p, u, ok := strings.Cut(v, "=")
		if !ok || !strings.HasPrefix(p, "/") || !strings.HasPrefix(u, "https://") {
			return nil, usagef("--item needs <absolute remote path>=<https URL>, got %q", v)
		}
		it := map[string]string{"path": p, urlKey: u}
		if h := sums[p]; h != "" {
			it["sha256"] = h
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return nil, usagef("give at least one --item <remote path>=<https URL> (or --items-file)")
	}
	if len(items) > 1000 {
		return nil, usagef("at most 1000 items per call")
	}
	return items, nil
}

func sliceBatchCmd(name, short, route, urlKey, okKey string) *Command {
	return &Command{Name: name, Short: short, Args: "<slice>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Var(new(sliceList), "item", "<remote path>=<link on your Hostwolf storage> (repeatable)")
			if name == "import" {
				f.Var(new(sliceList), "sha256", "<remote path>=<sha256 hex> to check an imported file (repeatable)")
			}
			f.String("items-file", "", "A JSON file with an array of items instead of --item")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			items, err := sliceItems(c, urlKey)
			if err != nil {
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
			r, err := sliceDo(c, cl, "POST", "/hostwolf/slices/"+pe(id)+"/files/"+route, nil, map[string]any{"items": items})
			if err != nil {
				return err
			}
			if c.JSON {
				if err := printJSON(c, r.Data); err != nil {
					return err
				}
			} else {
				rows := [][]string{}
				for _, e := range list(field(r.Data, okKey)) {
					rows = append(rows, []string{"ok", str(e, "path"), ""})
				}
				for _, e := range list(field(r.Data, "failed")) {
					rows = append(rows, []string{"failed", str(e, "path"), firstNonEmpty(str(e, "error"), str(e, "message"))})
				}
				table(c, []string{"result", "path", "error"}, rows)
			}
			if len(list(field(r.Data, "failed"))) > 0 {
				return &ExitError{Code: exitError, Msg: "Some items failed."}
			}
			return nil
		}}
}

func sliceFilesCmd() *Command {
	get := &Command{Name: "get", Short: "Download a file from a slice (to --output, else to standard output)", Args: "<slice> <remote-path>", MinArgs: 2, MaxArgs: 2,
		Flags: func(f *flagSet) { f.String("output", "", "Write to this local file") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "GET", Path: "/hostwolf/slices/" + pe(id) + "/files", Query: url.Values{"path": {c.Arg(1)}}})
			if err != nil {
				return err
			}
			if o := c.String("output"); o != "" {
				if err := os.WriteFile(o, r.Raw, 0o644); err != nil {
					return err
				}
				c.Info("Wrote %d bytes to %s", len(r.Raw), o)
				return nil
			}
			_, err = c.Env.Stdout.Write(r.Raw)
			return err
		}}
	put := &Command{Name: "put", Short: "Upload a local file (or - for standard input) into a slice", Args: "<slice> <remote-path> <local-file|->", MinArgs: 3, MaxArgs: 3,
		Long: "Creates or replaces the file. Up to 64 MiB. --mode sets the file mode, e.g. 0755.",
		Flags: func(f *flagSet) {
			f.String("mode", "", "Octal file mode such as 0644")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			const limit = 64 << 20
			var b []byte
			var err error
			if c.Arg(2) == "-" {
				b, err = io.ReadAll(io.LimitReader(c.Env.Stdin, limit+1))
			} else {
				// Size first, then at most limit+1 bytes: a multi-GiB local file is refused without being read into memory (A22 audit).
				f, oerr := os.Open(c.Arg(2))
				if oerr != nil {
					return usagef("cannot read %s: %v", c.Arg(2), oerr)
				}
				if st, serr := f.Stat(); serr == nil && st.Size() > limit {
					f.Close()
					return usagef("the file is over 64 MiB")
				}
				b, err = io.ReadAll(io.LimitReader(f, limit+1))
				f.Close()
			}
			if err != nil {
				return usagef("cannot read %s: %v", c.Arg(2), err)
			}
			if len(b) > limit {
				return usagef("the file is over 64 MiB")
			}
			q := url.Values{"path": {c.Arg(1)}}
			if m := c.String("mode"); m != "" {
				q.Set("mode", m)
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PUT", Path: "/hostwolf/slices/" + pe(id) + "/files", Query: q, RawBody: b, ContentType: "application/octet-stream", Headers: sliceIdem(c), Idempotent: true})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			kv(c, "Path", str(r.Data, "path"), "Size", str(r.Data, "size"))
			return nil
		}}
	ls := &Command{Name: "list", Short: "List the files in a directory of a slice (default /workspace)", Args: "<slice> [path]", MinArgs: 1, MaxArgs: 2,
		Flags: func(f *flagSet) { f.Bool("recursive", false, "Include subdirectories") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			q := url.Values{}
			if p := c.Arg(1); p != "" {
				q.Set("path", p)
			}
			if c.Bool("recursive") {
				q.Set("recursive", "true")
			}
			d, err := cl.Get("/hostwolf/slices/"+pe(id)+"/files/list", q)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			rows := list(firstNonNil(field(d, "entries"), field(d, "files"), field(d, "data"), d))
			out := make([][]string, 0, len(rows))
			for _, r := range rows {
				out = append(out, []string{firstNonEmpty(str(r, "path"), str(r, "name")), firstNonEmpty(str(r, "type"), str(r, "kind")), str(r, "size")})
			}
			table(c, []string{"path", "type", "size"}, out)
			return nil
		}}
	imp := sliceBatchCmd("import", "Download files into a slice from links on your Hostwolf storage (up to 1000 per call)", "import", "url", "imported")
	exp := sliceBatchCmd("export", "Upload files from a slice to presigned upload links on your Hostwolf storage (up to 1000 per call)", "export", "put_url", "uploaded")
	return &Command{Name: "files", Short: "Read, write, list, import and export files in a slice", Sub: []*Command{ls, get, put, imp, exp}}
}

func firstNonNil(v ...any) any {
	for _, x := range v {
		if x != nil {
			return x
		}
	}
	return nil
}

// ---- tickets and route tokens -------------------------------------------------------------------

func sliceTicketCmd() *Command {
	return &Command{Name: "tickets", Short: "Get a ticket for the live stream of a slice's commands or logs", Args: "<slice>", MinArgs: 1, MaxArgs: 1,
		Long: `A ticket is the credential for a WebSocket (wss://stream.hostwolf.net/v1/stream?ticket=<ticket>): open the printed url right away. It is valid for about a minute
and for one connection. --purpose is exec (all commands of the slice, default), exec:<exec id> (one command) or logs.`,
		Flags: func(f *flagSet) {
			f.String("purpose", "", "exec (default), exec:<exec id> or logs")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			var body any
			if p := c.String("purpose"); p != "" {
				if p != "exec" && p != "logs" && !strings.HasPrefix(p, "exec:") {
					return usagef("--purpose must be exec, logs or exec:<id>")
				}
				body = map[string]any{"purpose": p}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := sliceDo(c, cl, "POST", "/hostwolf/slices/"+pe(id)+"/tickets", nil, body)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			kv(c, "URL", str(r.Data, "url"), "Ticket", str(r.Data, "ticket"), "Expires", str(r.Data, "expires_at"))
			return nil
		}}
}

func sliceRouteTokensCmd() *Command {
	rotate := &Command{Name: "rotate", Short: "Issue new route tokens for a slice's published ports (the old ones stop at once; needs --confirm)", Args: "<slice>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Int("port", 0, "Only this port (default: all published ports)")
			confirmFlag(f, "Rotate the tokens: clients using the old ones are locked out")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			if err := needConfirm(c, "rotate the route tokens (the old ones stop working at once)"); err != nil {
				return err
			}
			body := map[string]any{}
			if c.IsSet("port") {
				if p := c.Int("port"); p < 1 || p > 65535 {
					return usagef("--port must be from 1 to 65535")
				}
				body["port"] = c.Int("port")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			id, err := resolveSlice(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := sliceDo(c, cl, "POST", "/hostwolf/slices/"+pe(id)+"/route-tokens/rotate", nil, body)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, map[string]any{"endpoints": field(r.Data, "endpoints")}, nil)
			return nil
		}}
	return &Command{Name: "route-tokens", Short: "Tokens that guard a slice's published ports", Sub: []*Command{rotate}}
}

// ---- images and builds --------------------------------------------------------------------------

func sliceImageImportCmd() *Command {
	return &Command{Name: "import", Short: "Import an image of your own by digest from a registry (stored images are billed per GiB-month; needs --confirm)", Args: "<registry/repo@sha256:…>", MinArgs: 1, MaxArgs: 1,
		Long: "Imports by digest (registry/repo@sha256:...) or by a tag that is resolved to its digest, from an allowed registry. The import runs in the background: poll 'slices images get <image>' until its state is ready. Stored images are billed per GiB-month until you delete them. An image can be at most 10 GiB: a bigger one is refused before anything is copied (it says the image's size and the limit). Large images are copied one at a time. If our image service fails during the copy the image ends failed with registry_unavailable or import_busy: nothing is charged, import it again.",
		Flags: func(f *flagSet) {
			f.String("workspace", "", "Make the image available in this workspace only")
			f.String("username", "", "Registry user for a private image (not supported yet: only public images can be imported)")
			f.String("password-file", "", "File with the registry password (never pass it on the command line)")
			f.Var(new(sliceList), "label", "Label key=value (repeatable)")
			confirmFlag(f, "Import and store the image")
			idemFlag(f)
			f.Int("wait", 600, "Seconds to wait while the build pool is starting a machine (0 returns at once)")
		},
		Run: func(c *Ctx) error {
			if !c.Bool("confirm") {
				return &ExitError{Code: exitConfirm, Msg: "Not done: a stored image is billed per GiB-month until you delete it (" + slicePricingNote + ").\nRun the same command again with --confirm to go ahead."}
			}
			body := map[string]any{"source": c.Arg(0)}
			if v := c.String("workspace"); v != "" {
				body["workspace"] = v
			}
			labels, err := sliceKeyValues("label", sliceStrings(c, "label"))
			if err != nil {
				return err
			}
			if len(labels) > 0 {
				body["labels"] = labels
			}
			if u := c.String("username"); u != "" {
				p := c.String("password-file")
				if p == "" {
					return usagef("--username needs --password-file")
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return usagef("--password-file: %v", err)
				}
				body["pull_auth"] = map[string]string{"username": u, "password": strings.TrimRight(string(b), "\r\n")}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			r, err := slicePostStarting(c, cl, "/hostwolf/slices/images", body, "import", "The import is starting: the build pool is making a machine ready, which can take a few minutes.")
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			if str(r.Data, "state") == "importing" {
				c.Info("Importing. Check: hostwolf apps slices images get %s", str(r.Data, "id"))
			}
			return nil
		}}
}

func sliceBuildStartCmd() *Command {
	return &Command{Name: "start", Short: "Build an image from a Dockerfile (billed per second; needs --confirm)", MaxArgs: 0,
		Long: "Builds from an archive at an HTTPS URL (--context-url) or from a git repository (--git-url, with --git-ref and --git-path). The build runs in the background: follow it with 'slices builds get|logs|cancel'. The result is an image of your own (image_id).",
		Flags: func(f *flagSet) {
			f.String("context-url", "", "HTTPS URL of an archive with the build context")
			f.String("git-url", "", "Git repository with the build context")
			f.String("git-ref", "", "Branch, tag or commit")
			f.String("git-path", "", "Sub-directory of the repository")
			f.String("image-ref", "", "Your name for the result")
			f.String("dockerfile", "", "Path of the Dockerfile in the context")
			f.Int("timeout", 0, "Stop the build after this many seconds")
			f.String("egress", "", "Network while building: off, allowlist or internet")
			f.Var(new(sliceList), "egress-host", "Host allowed with --egress allowlist (repeatable)")
			f.String("workspace", "", "Workspace")
			f.Var(new(sliceList), "label", "Label key=value (repeatable)")
			confirmFlag(f, "Start the build")
			idemFlag(f)
			f.Int("wait", 600, "Seconds to wait while the build pool is starting a machine (0 returns at once)")
		},
		Run: func(c *Ctx) error {
			ctxURL, git := c.String("context-url"), c.String("git-url")
			if (ctxURL == "") == (git == "") {
				return usagef("give exactly one of --context-url and --git-url")
			}
			context := map[string]any{}
			if ctxURL != "" {
				context["url"] = ctxURL
			} else {
				g := map[string]any{"url": git}
				for flag, key := range map[string]string{"git-ref": "ref", "git-path": "path"} {
					if v := c.String(flag); v != "" {
						g[key] = v
					}
				}
				context["git"] = g
			}
			body := map[string]any{"context": context}
			for flag, key := range map[string]string{"image-ref": "image_ref", "dockerfile": "dockerfile_path", "workspace": "workspace"} {
				if v := c.String(flag); v != "" {
					body[key] = v
				}
			}
			if c.IsSet("timeout") {
				if c.Int("timeout") < 1 {
					return usagef("--timeout must be 1 or more")
				}
				body["timeout_s"] = c.Int("timeout")
			}
			if m := c.String("egress"); m != "" {
				if m != "off" && m != "allowlist" && m != "internet" {
					return usagef("--egress must be off, allowlist or internet")
				}
				eg := map[string]any{"mode": m}
				if h := sliceStrings(c, "egress-host"); len(h) > 0 {
					eg["hosts"] = h
				}
				body["egress"] = eg
			}
			labels, err := sliceKeyValues("label", sliceStrings(c, "label"))
			if err != nil {
				return err
			}
			if len(labels) > 0 {
				body["labels"] = labels
			}
			if !c.Bool("confirm") {
				return &ExitError{Code: exitConfirm, Msg: "Not done: builds are billed per second while they run (" + slicePricingNote + ").\nRun the same command again with --confirm to go ahead."}
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			r, err := slicePostStarting(c, cl, "/hostwolf/slices/builds", body, "build", "The build is starting: the build pool is making a machine ready, which can take a few minutes.")
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceText(c, r.Data, nil)
			c.Info("Follow it: hostwolf apps slices builds logs %s --follow", str(r.Data, "id"))
			return nil
		}}
}

func sliceBuildLogsCmd() *Command {
	return &Command{Name: "logs", Short: "Show a build's log", Args: "<build>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.String("since", "", "Only entries after this sequence number")
			f.String("limit", "", "Entries per page")
			f.Bool("follow", false, "Keep reading until the build's log ends")
		},
		Run: func(c *Ctx) error {
			extra := url.Values{}
			if v := c.String("limit"); v != "" {
				extra.Set("limit", v)
			}
			return sliceFollowPages(c, "/hostwolf/slices/builds/"+pe(c.Arg(0))+"/logs", extra)
		}}
}

// ---- events, usage, workspace limits ------------------------------------------------------------

func sliceEventsCmd() *Command {
	return &Command{Name: "events", Short: "Show your team's slice events (usage, state changes), oldest first", MaxArgs: 0,
		Long: "Events after the cursor --after (0 = from the start). Read on with the printed next cursor. --follow keeps polling.",
		Flags: func(f *flagSet) {
			f.String("after", "", "Cursor: the next_cursor of the last page (default: from the start)")
			f.Int("limit", 0, "Events per page")
			f.String("types", "", "Comma-separated event types, e.g. usage,slice.started")
			f.Bool("follow", false, "Keep polling for new events")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			after := c.String("after")
			for {
				q := url.Values{}
				if after != "" {
					q.Set("after", after)
				}
				if c.Int("limit") > 0 {
					q.Set("limit", strconv.Itoa(c.Int("limit")))
				}
				if v := c.String("types"); v != "" {
					q.Set("types", v)
				}
				d, err := cl.Get("/hostwolf/slices/events", q)
				if err != nil {
					return err
				}
				events := list(field(d, "events"))
				if c.JSON {
					if err := printJSON(c, d); err != nil {
						return err
					}
				} else if len(events) > 0 || !c.Bool("follow") {
					rows := make([][]string, 0, len(events))
					for _, e := range events {
						rows = append(rows, []string{str(e, "id"), str(e, "type"), str(e, "at"), str(e, "data.slice_id"), str(e, "data.workspace")})
					}
					table(c, []string{"id", "type", "at", "slice", "workspace"}, rows)
				}
				if n := str(d, "next_cursor"); n != "" {
					after = n
				}
				if !c.Bool("follow") {
					if !c.JSON && after != "" {
						c.Info("Next: --after %s", after)
					}
					return nil
				}
				cl.Sleep(5 * time.Second)
			}
		}}
}

// sliceTime accepts an RFC 3339 time or a date (UTC midnight).
func sliceTime(flag, v string) (string, error) {
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return v, nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	return "", usagef("--%s must be a date (2026-11-01) or an RFC 3339 time, got %q", flag, v)
}

func sliceUsageCmd() *Command {
	summary := &Command{Name: "summary", Short: "What your slices used between two times, per workspace (at most 93 days)", MaxArgs: 0,
		Flags: func(f *flagSet) {
			f.String("from", "", "Start: a date or RFC 3339 time")
			f.String("to", "", "End: a date or RFC 3339 time")
		},
		Run: func(c *Ctx) error {
			if c.String("from") == "" || c.String("to") == "" {
				return usagef("--from and --to are required")
			}
			from, err := sliceTime("from", c.String("from"))
			if err != nil {
				return err
			}
			to, err := sliceTime("to", c.String("to"))
			if err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/slices/usage/summary", url.Values{"from": {from}, "to": {to}})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			rows := [][]string{}
			for _, g := range list(field(d, "groups")) {
				h := ""
				if ms, ok := num(g, "billable_ms"); ok {
					h = fmt.Sprintf("%.2f", ms/3600000)
				}
				rows = append(rows, []string{str(g, "workspace"), str(g, "billable_ms"), h, str(g, "events")})
			}
			table(c, []string{"workspace", "billable_ms", "billable_hours", "events"}, rows)
			if per := list(field(d, "charges.slices")); len(per) > 0 {
				fmt.Fprintln(c.Env.Stdout)
				charged := [][]string{}
				for _, sl := range per {
					charged = append(charged, []string{str(sl, "slice_id"), str(sl, "workspace"), str(sl, "charged_micros"), str(sl, "charged_usd")})
				}
				table(c, []string{"slice", "workspace", "charged_micros", "charged_usd"}, charged)
			}
			return nil
		}}
	return &Command{Name: "usage", Short: "What your slices used (to reconcile your invoice)", Sub: []*Command{summary}}
}

var sliceLimitNames = []struct{ flag, key, kind string }{
	{"max-concurrent", "max_concurrent", "int"}, {"max-cpu-millis", "max_cpu_millis", "int"}, {"max-size", "max_size", "string"},
	{"creates-per-s", "creates_per_s", "float"}, {"execs-per-s", "execs_per_s", "float"}, {"max-volumes", "max_volumes", "int"},
	{"volume-quota-gib", "volume_quota_gib", "int"}, {"image-quota-gib", "image_quota_gib", "int"}, {"max-spend-per-day", "max_spend_usd_per_day", "float"},
}

func sliceWorkspacesCmd() *Command {
	get := &Command{Name: "get", Short: "Show a workspace's limits", Args: "<workspace>", MinArgs: 1, MaxArgs: 1,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/slices/workspaces/"+pe(c.Arg(0))+"/limits", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			sliceLimitsText(c, d)
			return nil
		}}
	put := &Command{Name: "put", Short: "Change a workspace's limits (what you leave out is kept; --reset puts a limit back to your team's default; needs --confirm)", Args: "<workspace>", MinArgs: 1, MaxArgs: 1,
		Long: "Changes only the limits you give: every other limit keeps its current value (a workspace never set starts from your team's grant). --reset <limit> puts one limit back to your team's default, or clears an optional limit and the daily spend cap (repeatable; the names are the flags without --, e.g. --reset max-spend-per-day). Values above your team's caps are refused.",
		Flags: func(f *flagSet) {
			f.Int("max-concurrent", 0, "Most slices at once")
			f.Int("max-cpu-millis", 0, "Most CPU in thousandths of a core")
			f.String("max-size", "", "Largest size: small, compact, medium, large or xlarge")
			f.Var(new(sliceList), "class", "Allowed pool (repeatable)")
			f.Var(new(sliceList), "egress-mode", "Allowed egress mode: off, allowlist or internet (repeatable)")
			f.Var(new(sliceList), "egress-host", "Host allowed with the allowlist mode (repeatable)")
			f.Float64("creates-per-s", 0, "Slice creates per second")
			f.Float64("execs-per-s", 0, "Commands per second")
			f.Int("max-volumes", 0, "Most volumes")
			f.Int("volume-quota-gib", 0, "Total volume size in GiB")
			f.Int("image-quota-gib", 0, "Total size of your images in GiB")
			f.Float64("max-spend-per-day", 0, "Daily spend cap in USD")
			f.Var(new(sliceList), "reset", "Put a limit back to the team default, or clear it (repeatable): max-concurrent, max-cpu-millis, max-size, class, egress-mode, egress-host, creates-per-s, execs-per-s, max-volumes, volume-quota-gib, image-quota-gib, max-spend-per-day")
			f.String("from-file", "", "A JSON file with the limits to change (null resets a limit)")
			confirmFlag(f, "Change the limits")
			idemFlag(f)
		},
		Run: func(c *Ctx) error {
			body := map[string]any{}
			if p := c.String("from-file"); p != "" {
				b, err := os.ReadFile(p)
				if err != nil {
					return usagef("--from-file: %v", err)
				}
				if err := json.Unmarshal(b, &body); err != nil {
					return usagef("--from-file is not a JSON object: %v", err)
				}
			}
			for _, l := range sliceLimitNames {
				if !c.IsSet(l.flag) {
					continue
				}
				switch l.kind {
				case "int":
					body[l.key] = c.Int(l.flag)
				case "float":
					body[l.key] = c.Float(l.flag)
				default:
					body[l.key] = c.String(l.flag)
				}
			}
			for flag, key := range map[string]string{"class": "classes", "egress-mode": "egress_modes", "egress-host": "egress_allowed_hosts"} {
				if v := sliceStrings(c, flag); len(v) > 0 {
					body[key] = v
				}
			}
			for _, name := range sliceStrings(c, "reset") {
				key := ""
				for _, l := range sliceLimitNames {
					if l.flag == name {
						key = l.key
					}
				}
				switch name {
				case "class":
					key = "classes"
				case "egress-mode":
					key = "egress_modes"
				case "egress-host":
					key = "egress_allowed_hosts"
				}
				if key == "" {
					return usagef("--reset %s: not a limit", name)
				}
				body[key] = nil // explicit null: the team default, or cleared
			}
			if len(body) == 0 {
				return usagef("give at least one limit (or --reset, or --from-file)")
			}
			if err := needConfirm(c, "change the limits of workspace "+c.Arg(0)); err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			r, err := sliceDo(c, cl, "PUT", "/hostwolf/slices/workspaces/"+pe(c.Arg(0))+"/limits", nil, body)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			sliceLimitsText(c, r.Data)
			return nil
		}}
	limits := &Command{Name: "limits", Short: "Limits of a workspace: slices, size, pools, network, rates, volumes, spend", Sub: []*Command{get, put}, Default: ""}
	list := sliceRouteCommand(sliceRoute{"workspaces", "list", "GET", "/hostwolf/slices/workspaces", "", "List your workspaces with what each holds (slices, volumes, images)", false, []string{"cursor", "limit"},
		[]string{"workspace", "slices_running", "slices_total", "volumes", "volume_gib", "images", "image_bytes", "created_at"}})
	del := sliceRouteCommand(sliceRoute{"workspaces", "delete", "DELETE", "/hostwolf/slices/workspaces/%s", "<workspace>", "Delete an empty workspace (refused while it holds slices, volumes or images; needs --confirm)", true, nil, nil})
	return &Command{Name: "workspaces", Short: "Workspaces split a team's slices into separate groups", Default: "list", Sub: []*Command{list, del, limits}}
}

func sliceLimitsText(c *Ctx, d any) {
	kv(c, "Workspace", str(d, "workspace"), "Max concurrent", str(d, "max_concurrent"), "Max CPU millis", str(d, "max_cpu_millis"), "Max size", str(d, "max_size"),
		"Classes", str(d, "classes"), "Egress modes", str(d, "egress_modes"), "Egress hosts", str(d, "egress_allowed_hosts"), "Creates per second", str(d, "creates_per_s"),
		"Execs per second", str(d, "execs_per_s"), "Max volumes", str(d, "max_volumes"), "Volume quota GiB", str(d, "volume_quota_gib"), "Image quota GiB", str(d, "image_quota_gib"),
		"Max spend per day (USD)", str(d, "max_spend_usd_per_day"))
}
