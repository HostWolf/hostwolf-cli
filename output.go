package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"
)

type flagSet = flag.FlagSet

func printJSON(c *Ctx, v any) error {
	enc := json.NewEncoder(c.Env.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(neutral(v))
}

// Customers never see which cloud runs a server. --json passes the API's
// answer through, so anything in it that names the cloud is left out: keys
// such as provider, provider_id or server_type, and values such as an older
// region id, or a region, location or node name with the cloud in it. Names and
// other text the customer chose are kept.
// The cloud and plan names are stored rot13-encoded so the published binary
// does not spell them out (leak audit 2026-10-19: `strings` showed them).
var (
	cloudNames  = rot13("urgmare|ihyge|hcpybhq|biu|qvtvgnybprna")
	cloudPlans  = rot13(`^(pk|pck|ppk|pnk)[0-9]+$|^(ip2|iuc|ius|ibp|iqp)-|^[0-9]+kPCH-[0-9]+TO$|^(QRI|FGNEGRE|UVZRZ|UVPCH)-`)
	cloudKey    = regexp.MustCompile(`(?i)^(provider|provider_.*|.*_provider|.*_provider_.*|server_type|monthly_cost|.*(` + cloudNames + `).*)$`)
	cloudPrefix = regexp.MustCompile(`(?i)^(` + cloudNames + `):`)
	cloudValue  = regexp.MustCompile(`(?i)` + cloudNames + `|` + rot13("iap") + `|` + cloudPlans)
	placeKey    = regexp.MustCompile(`(?i)^(region|region_id|location|location_id|node|node_name|zone|plan|datacenter|tier|console_type)$`)
)

func neutral(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if cloudKey.MatchString(k) {
				continue
			}
			if s, ok := x.(string); ok && (cloudPrefix.MatchString(s) || placeKey.MatchString(k) && cloudValue.MatchString(s)) {
				continue
			}
			out[k] = neutral(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = neutral(x)
		}
		return out
	}
	return v
}

// table prints rows under headers, aligned.
func table(c *Ctx, headers []string, rows [][]string) {
	if len(rows) == 0 {
		c.Info("Nothing to show.")
		return
	}
	tw := tabwriter.NewWriter(c.Env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	tw.Flush()
}

// kv prints "Key: value" lines, skipping empty values.
func kv(c *Ctx, pairs ...string) {
	tw := tabwriter.NewWriter(c.Env.Stdout, 0, 0, 2, ' ', 0)
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			continue
		}
		fmt.Fprintf(tw, "%s:\t%s\n", pairs[i], pairs[i+1])
	}
	tw.Flush()
}

// field walks a dotted path through decoded JSON.
func field(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func str(v any, path string) string {
	switch t := field(v, path).(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "yes"
		}
		return "no"
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []any:
		var parts []string
		for _, x := range t {
			parts = append(parts, fmt.Sprint(x))
		}
		return strings.Join(parts, ", ")
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func num(v any, path string) (float64, bool) {
	switch t := field(v, path).(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

func boolean(v any, path string) bool {
	b, _ := field(v, path).(bool)
	return b
}

func list(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		if d, ok := t["data"].([]any); ok {
			return d
		}
	}
	return nil
}

// money formats a USD amount ("$9.11"); empty when missing.
func money(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	return fmt.Sprintf("$%.2f", f)
}

// bytesHuman writes a byte count with decimal units (1 GB = 1,000,000,000 bytes), like the console and the pricing page: 18240 -> 18.2 KB.
func bytesHuman(n float64) string { return bytesText(n) }

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// maskURL hides the password in a connection URL.
func maskURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return s
	}
	if _, has := u.User.Password(); !has {
		return s
	}
	return strings.Replace(s, ":"+userPassword(u)+"@", ":****@", 1)
}

func userPassword(u *url.URL) string {
	// The raw (still escaped) password as it appears in the string.
	raw := u.User.String()
	if i := strings.Index(raw, ":"); i >= 0 {
		return raw[i+1:]
	}
	return ""
}

func openBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}

// openOrPrint prints a URL and opens it in the browser with --open.
func openOrPrint(c *Ctx, u string) {
	c.Println(u)
	if c.Bool("open") && c.Env.OpenURL != nil {
		if err := c.Env.OpenURL(u); err != nil {
			c.Info("Could not open a browser (%s); open the link above yourself.", err)
		}
	}
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func readSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return line, nil
}

// needConfirm stops with exit code 3 unless --confirm was given.
func needConfirm(c *Ctx, what string) error {
	if c.Bool("confirm") {
		return nil
	}
	return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: this would %s.\nRun the same command again with --confirm to go ahead.", what)}
}

func confirmFlag(f *flag.FlagSet, usage string) { f.Bool("confirm", false, usage) }

func rot13(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = 'a' + (c-'a'+13)%26
		case c >= 'A' && c <= 'Z':
			b[i] = 'A' + (c-'A'+13)%26
		}
	}
	return string(b)
}
