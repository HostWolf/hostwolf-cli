package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const defaultDL = "https://hostwolf.net/dl/cli"

// Latest is dl/cli/latest.json.
type Latest struct {
	Version  string `json:"version"`
	Released string `json:"released,omitempty"`
	Install  struct {
		Unix    string `json:"unix"`
		Windows string `json:"windows"`
	} `json:"install"`
	Files map[string]struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	} `json:"files"`
}

func dlBase(env *Env) string {
	if v := env.Getenv("HOSTWOLF_DL_URL"); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultDL
}

func platformKey() string { return runtime.GOOS + "-" + runtime.GOARCH }

func fetchLatest(env *Env, timeout time.Duration) (*Latest, error) {
	req, _ := http.NewRequest("GET", dlBase(env)+"/latest.json", nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	res, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not check for updates: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("could not check for updates: %s answered HTTP %d", dlBase(env), res.StatusCode)
	}
	var l Latest
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&l); err != nil || l.Version == "" {
		return nil, fmt.Errorf("could not check for updates: latest.json is not valid")
	}
	return &l, nil
}

// newer reports whether version a is newer than b (x.y.z, dev builds are oldest).
func newer(a, b string) bool {
	pa, pb := parseVer(a), parseVer(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseVer(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

type updateState struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

// maybeNotifyUpdate checks dl/cli/latest.json at most once a day and prints a
// one-line notice on stderr when a newer version exists.
func maybeNotifyUpdate(env *Env) {
	if env.Getenv("HOSTWOLF_NO_UPDATE_CHECK") != "" || env.Getenv("CI") != "" || version == "0.0.0-dev" || !env.StderrIsTerminal {
		return
	}
	dir, err := configDir(env)
	if err != nil {
		return
	}
	path := filepath.Join(dir, "update-check.json")
	var st updateState
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if time.Since(st.CheckedAt) < 24*time.Hour {
		return
	}
	st.CheckedAt = time.Now()
	if l, err := fetchLatest(env, 3*time.Second); err == nil {
		st.Latest = l.Version
		if newer(l.Version, version) {
			fmt.Fprintf(env.Stderr, "\nHostwolf CLI %s is out (you have %s). Run 'hostwolf update'.\n", l.Version, version)
		}
	}
	_ = os.MkdirAll(dir, 0o700)
	b, _ := json.Marshal(st)
	_ = os.WriteFile(path, b, 0o600)
}

func versionCmd() *Command {
	return &Command{
		Name: "version", Short: "Print the version and check for a newer one", MaxArgs: 0,
		Run: func(c *Ctx) error {
			out := map[string]any{"version": version, "os": runtime.GOOS, "arch": runtime.GOARCH}
			var latest *Latest
			var lerr error
			if !c.Bool("no-update-check") {
				latest, lerr = fetchLatest(c.Env, 5*time.Second)
				if latest != nil {
					out["latest"] = latest.Version
					out["update_available"] = newer(latest.Version, version)
				}
			}
			if c.JSON {
				return printJSON(c, out)
			}
			c.Printf("hostwolf %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
			switch {
			case lerr != nil:
				c.Info("%s", lerr)
			case latest != nil && newer(latest.Version, version):
				c.Printf("A newer version is out: %s. Run 'hostwolf update'.\n", latest.Version)
			case latest != nil:
				c.Printf("This is the latest version.\n")
			}
			return nil
		},
	}
}

func updateCmd() *Command {
	return &Command{
		Name: "update", Short: "Update the CLI to the latest version from hostwolf.net/dl", MaxArgs: 0,
		Long: "Downloads the latest binary for this system, checks its SHA-256 against latest.json and replaces this one.",
		Flags: func(f *flagSet) {
			f.Bool("check", false, "Only tell whether an update is available")
		},
		Run: func(c *Ctx) error {
			l, err := fetchLatest(c.Env, 15*time.Second)
			if err != nil {
				return err
			}
			if !newer(l.Version, version) {
				c.Printf("hostwolf %s is the latest version.\n", version)
				return nil
			}
			if c.Bool("check") {
				c.Printf("hostwolf %s is out (you have %s). Run 'hostwolf update'.\n", l.Version, version)
				return nil
			}
			f, ok := l.Files[platformKey()]
			if !ok || f.URL == "" || len(f.SHA256) != 64 {
				return fmt.Errorf("no %s build in latest.json; download it from %s", platformKey(), dlBase(c.Env))
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if r, err := filepath.EvalSymlinks(exe); err == nil {
				exe = r
			}
			if how := managedBy(exe); how != "" {
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("hostwolf %s is out. This copy was installed with a package manager; update it with: %s", l.Version, how)}
			}
			c.Info("Downloading hostwolf %s for %s…", l.Version, platformKey())
			req, _ := http.NewRequest("GET", f.URL, nil)
			req.Header.Set("User-Agent", userAgent)
			res, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
			if err != nil {
				return fmt.Errorf("download failed: %w", err)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				return fmt.Errorf("download failed: HTTP %d from %s", res.StatusCode, f.URL)
			}
			tmp, err := os.CreateTemp(filepath.Dir(exe), ".hostwolf-update-*")
			if err != nil {
				return fmt.Errorf("cannot write next to %s (%w); run the install command again instead:\n  %s", exe, err, installHint(l))
			}
			defer os.Remove(tmp.Name())
			h := sha256.New()
			if _, err := io.Copy(io.MultiWriter(tmp, h), res.Body); err != nil {
				tmp.Close()
				return fmt.Errorf("download failed: %w", err)
			}
			tmp.Close()
			if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, f.SHA256) {
				return fmt.Errorf("checksum mismatch (got %s, want %s); nothing was changed", got, f.SHA256)
			}
			if err := os.Chmod(tmp.Name(), 0o755); err != nil {
				return err
			}
			if runtime.GOOS == "windows" {
				// A running .exe can be renamed but not overwritten.
				old := exe + ".old"
				_ = os.Remove(old)
				if err := os.Rename(exe, old); err != nil {
					return err
				}
			}
			if err := os.Rename(tmp.Name(), exe); err != nil {
				return fmt.Errorf("could not replace %s: %w", exe, err)
			}
			c.Printf("Updated hostwolf %s → %s.\n", version, l.Version)
			return nil
		},
	}
}

// managedBy: the command that updates a copy installed by npm or pipx (replacing its binary would be undone, or break it).
func managedBy(exe string) string {
	p := filepath.ToSlash(exe)
	switch {
	case strings.Contains(p, "/node_modules/@hostwolf/"):
		return "npm install -g @hostwolf/cli@latest"
	case strings.Contains(p, "/pipx/venvs/"):
		return "pipx upgrade hostwolf-cli"
	case strings.Contains(p, "/site-packages/"):
		return "pip install --upgrade hostwolf-cli"
	}
	return ""
}

func installHint(l *Latest) string {
	if runtime.GOOS == "windows" {
		if l.Install.Windows != "" {
			return l.Install.Windows
		}
		return "irm https://hostwolf.net/dl/cli/install.ps1 | iex"
	}
	if l.Install.Unix != "" {
		return l.Install.Unix
	}
	return "curl -fsSL https://hostwolf.net/dl/cli/install.sh | sh"
}
