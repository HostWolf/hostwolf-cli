package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// signedClient fetches a signed export link: no API token, no redirects, no overall timeout shorter than a big ZIP needs.
var signedClient = &http.Client{Timeout: 2 * time.Hour, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

// accountCmd is the top-level 'hostwolf account': the same tree as 'hostwolf apps account' (the team commands) plus the data export.
func accountCmd() *Command {
	return &Command{
		Name: "account", Short: "Your account's data: export everything Hostwolf holds about you or your team",
		Long: `'hostwolf account export' asks for a ZIP of JSON and CSV files with your account's data (--scope user)
or your team's (--scope team, team owners only). Secret values are never in it.
Team members, invitations and tokens are under 'hostwolf apps team'.`,
		Sub: []*Command{accountExportCmd()},
	}
}

func accountExportCmd() *Command {
	return &Command{
		Name: "export", Short: "Request, list and download a ZIP of your account's or your team's data", Default: "list",
		Long: `The ZIP holds JSON and CSV files (one pair per dataset, plus manifest.json) and never a secret:
no passwords, API token values, deploy keys, environment variable values, database passwords, webhook secrets or 2FA secrets.
--scope user: your profile, team memberships, sign-in identities, sessions, API token metadata, the audit entries you made, mobile alert settings, VPS access logs, command runs and credit top-ups.
--scope team: the team, its members, resources (secret values removed), billing, usage and audit log. Team owners only.
One request per 24 hours per scope. The download link is valid for 7 days after the request.`,
		Sub: []*Command{accountExportRequestCmd(), accountExportListCmd(), accountExportGetCmd(), accountExportDownloadCmd()},
	}
}

func exportWaitFlags(f *flagSet) {
	f.Int("timeout", 600, "Seconds to wait for the export to be ready")
}

func accountExportRequestCmd() *Command {
	return &Command{
		Name: "request", Short: "Ask for an export of your data (--scope user) or your team's (--scope team)", MaxArgs: 0,
		Examples: []string{"hostwolf account export request", "hostwolf account export request --scope team --wait"},
		Flags: func(f *flagSet) {
			f.String("scope", "user", "user: your own data, team: the team's data (owners only)")
			f.Bool("wait", false, "Wait until the export is ready")
			exportWaitFlags(f)
		},
		Run: func(c *Ctx) error {
			scope := strings.ToLower(c.String("scope"))
			if scope != "user" && scope != "team" {
				return usagef("--scope must be user or team")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("POST", "/account/exports", map[string]any{"scope": scope})
			if err != nil {
				return err
			}
			if c.Bool("wait") {
				if d, err = waitExportReady(c, cl, str(d, "id"), c.Int("timeout")); err != nil {
					return err
				}
			}
			if c.JSON {
				return printJSON(c, d)
			}
			printExport(c, d, false)
			id := str(d, "id")
			if str(d, "status") != "ready" {
				c.Printf("It is built in the background and a mail with the link is sent when it is ready.\n")
			}
			c.Printf("Download it with: hostwolf account export download %s\n", id)
			return nil
		},
	}
}

func accountExportListCmd() *Command {
	return &Command{
		Name: "list", Short: "List your data exports (newest first)", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/account/exports", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, e := range list(d) {
				rows = append(rows, []string{str(e, "id"), str(e, "scope"), str(e, "status"), exportSize(e), dateOf(str(e, "created_at")), dateOf(str(e, "expires_at"))})
			}
			table(c, []string{"ID", "SCOPE", "STATUS", "SIZE", "REQUESTED", "EXPIRES"}, rows)
			return nil
		},
	}
}

func accountExportGetCmd() *Command {
	return &Command{
		Name: "get", Short: "Show one export and, while it is ready, its download link", Args: "<id>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.Bool("wait", false, "Wait until the export is ready")
			exportWaitFlags(f)
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			var d any
			if c.Bool("wait") {
				d, err = waitExportReady(c, cl, c.Arg(0), c.Int("timeout"))
			} else {
				d, err = cl.Get("/account/exports/"+pe(c.Arg(0)), nil)
			}
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			printExport(c, d, true)
			return nil
		},
	}
}

func accountExportDownloadCmd() *Command {
	return &Command{
		Name: "download", Short: "Wait until the export is ready and save the ZIP", Args: "<id>", MinArgs: 1, MaxArgs: 1,
		Long: `Waits (up to --timeout seconds) until the export is ready, then saves the ZIP. The default file is
hostwolf-<scope>-export-<id>.zip in the current folder; --output names a file or an existing folder, - writes to standard output.
The file is readable by you only and an existing file is not replaced without --force.`,
		Flags: func(f *flagSet) {
			f.String("output", "", "File or folder to write to, or - for standard output")
			f.Bool("force", false, "Replace an existing file")
			exportWaitFlags(f)
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := waitExportReady(c, cl, c.Arg(0), c.Int("timeout"))
			if err != nil {
				return err
			}
			link := str(d, "download_url")
			if link == "" {
				return &ExitError{Code: exitError, Msg: "Error: the export is ready but has no download link. Try again in a minute."}
			}
			name := fmt.Sprintf("hostwolf-%s-export-%s.zip", firstNonEmpty(str(d, "scope"), "user"), str(d, "id"))
			target := c.String("output")
			switch {
			case target == "-":
			case target == "":
				target = name
			default:
				if st, err := os.Stat(target); err == nil && st.IsDir() {
					target = filepath.Join(target, name)
				}
			}
			n, err := fetchSignedExport(c, link, target, c.Bool("force"))
			if err != nil {
				return err
			}
			if target != "-" {
				c.Info("Saved %s (%s).", target, bytesHuman(float64(n)))
			}
			return nil
		},
	}
}

// waitExportReady polls the export until it is ready. A failed or expired export, or running out of --timeout seconds, is an error.
func waitExportReady(c *Ctx, cl *Client, id string, timeoutSeconds int) (any, error) {
	const interval = 3 * time.Second
	var waited time.Duration
	for {
		d, err := cl.Get("/account/exports/"+pe(id), nil)
		if err != nil {
			return nil, err
		}
		switch status := str(d, "status"); status {
		case "ready":
			return d, nil
		case "failed":
			return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the export failed: %s. Request a new one.", firstNonEmpty(strings.TrimRight(str(d, "error"), "."), "no reason given"))}
		case "expired":
			return nil, &ExitError{Code: exitError, Msg: "Error: the export expired. Request a new one."}
		default:
			if waited+interval > time.Duration(timeoutSeconds)*time.Second {
				return nil, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the export is still %s after %d seconds. Check it with: hostwolf account export get %s", status, timeoutSeconds, id)}
			}
		}
		if waited == 0 {
			c.Info("Waiting for the export to be built...")
		}
		cl.Sleep(interval)
		waited += interval
	}
}

// fetchSignedExport saves the ZIP behind a signed link to target (- is standard output) without the API token. The file is
// written next to the target and moved into place when complete, readable by the owner only.
func fetchSignedExport(c *Ctx, link, target string, force bool) (int64, error) {
	u, err := url.Parse(link)
	if err != nil || u.User != nil || !(u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return 0, &ExitError{Code: exitError, Msg: "Error: the download link is not an HTTPS link."}
	}
	if target != "-" && !force {
		if _, err := os.Stat(target); err == nil {
			return 0, usagef("%s exists. Choose another --output or add --force to replace it.", target)
		}
	}
	req, _ := http.NewRequest("GET", link, nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/zip, application/json")
	res, err := signedClient.Do(req)
	if err != nil {
		return 0, &ExitError{Code: exitError, Msg: "Error: the download failed: " + redactQuery(err.Error())}
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		msg := fmt.Sprintf("the download answered HTTP %d", res.StatusCode)
		if m := str(decodeJSONLoose(raw), "message"); m != "" {
			msg = m
		}
		return 0, &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s (HTTP %d). Request a new export if the link has expired.", strings.TrimRight(redactQuery(msg), "."), res.StatusCode)}
	}
	if target == "-" {
		return io.Copy(c.Env.Stdout, res.Body)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".hostwolf-export-*.part")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, res.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), target)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return 0, err
	}
	return n, nil
}

func printExport(c *Ctx, d any, withLink bool) {
	kv(c, "ID", str(d, "id"), "Scope", str(d, "scope"), "Status", str(d, "status"), "Size", exportSize(d),
		"Requested", str(d, "created_at"), "Expires", str(d, "expires_at"), "Error", str(d, "error"))
	if link := str(d, "download_url"); withLink && link != "" {
		c.Printf("Download link (works without a token until it expires):\n%s\n", link)
	}
}

func exportSize(e any) string {
	if n, ok := num(e, "size_bytes"); ok {
		return bytesHuman(n)
	}
	return ""
}

func dateOf(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// decodeJSONLoose decodes a small JSON answer, or nil when it is not JSON.
func decodeJSONLoose(raw []byte) any {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}
