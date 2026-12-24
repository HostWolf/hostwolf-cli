package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Saved is one product's saved sign-in.
type Saved struct {
	Token   string `json:"token"`
	URL     string `json:"url,omitempty"`
	Account string `json:"account,omitempty"`
	SavedAt string `json:"saved_at,omitempty"`
}

// Config is the credentials file (mode 0600).
type Config struct {
	Apps  *Saved `json:"apps,omitempty"`
	Games *Saved `json:"games,omitempty"`
}

func (c *Config) get(p *Product) *Saved {
	if p == productApps {
		return c.Apps
	}
	return c.Games
}

func (c *Config) set(p *Product, s *Saved) {
	if p == productApps {
		c.Apps = s
	} else {
		c.Games = s
	}
}

func configDir(env *Env) (string, error) {
	if d := env.Getenv("HOSTWOLF_CONFIG_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no config directory: %w (set HOSTWOLF_CONFIG_DIR)", err)
	}
	return filepath.Join(base, "hostwolf"), nil
}

func credentialsPath(env *Env) (string, error) {
	d, err := configDir(env)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "credentials.json"), nil
}

func loadConfig(env *Env) (*Config, error) {
	p, err := credentialsPath(env)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON; delete it and run 'hostwolf login' again", p)
	}
	return &c, nil
}

func saveConfig(env *Env, c *Config) (string, error) {
	p, err := credentialsPath(env)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp, err := os.CreateTemp(filepath.Dir(p), ".credentials-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", err
	}
	_ = os.Chmod(p, 0o600)
	return p, nil
}

// client builds an API client for the product from (in order) --token, the
// product's environment variables and the saved sign-in.
func (c *Ctx) client(p *Product) (*Client, error) {
	token := strings.TrimSpace(c.String("token"))
	base := c.Env.Getenv(p.URLEnv)
	if token == "" {
		for _, k := range p.TokenEnv {
			if v := strings.TrimSpace(c.Env.Getenv(k)); v != "" {
				token = v
				break
			}
		}
	}
	if token == "" || base == "" {
		cfg, err := loadConfig(c.Env)
		if err != nil {
			return nil, err
		}
		if s := cfg.get(p); s != nil {
			if token == "" {
				token = s.Token
			}
			if base == "" {
				base = s.URL
			}
		}
	}
	if token == "" {
		return nil, &ExitError{Code: exitAuth, Msg: fmt.Sprintf("Error: not signed in to %s.\nRun 'hostwolf login %s', or set %s (for CI). %s",
			p.Name, p.Key, p.TokenEnv[0], p.TokenHelp)}
	}
	if base == "" {
		base = p.DefaultURL
	}
	cl := newClient(p, base, token)
	cl.Language = c.Env.Getenv("HOSTWOLF_LANGUAGE")
	return cl, nil
}

func productByName(s string) *Product {
	switch strings.ToLower(s) {
	case "apps", "app":
		return productApps
	case "games", "game", "panel":
		return productGames
	}
	return nil
}

// whoAmI checks a token and returns a short description of its account.
func whoAmI(cl *Client) (string, error) {
	if cl.Product == productApps {
		d, err := cl.Get("/team", nil)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("team %s", str(d, "name")), nil
	}
	d, err := cl.Get("/account", nil)
	if err != nil {
		return "", err
	}
	d = unwrap(d)
	if e := str(d, "email"); e != "" {
		return e, nil
	}
	return str(d, "username"), nil
}

func loginCmd() *Command {
	return &Command{
		Name: "login", Short: "Save an API token for Hostwolf Apps and/or Hostwolf games",
		Args: "[apps|games]", MaxArgs: 1,
		Long: `Without a product, asks for both tokens (press Enter to skip one).
Tokens are checked against the API, then saved in your user config directory
(credentials.json, readable only by you). They are never printed.

  Hostwolf Apps token:  console.hostwolf.net → Keys & Tokens → API tokens
  Hostwolf games key:   panel.hostwolf.net → Account → API

For CI, skip login and set HOSTWOLF_APPS_TOKEN / HOSTWOLF_GAMES_TOKEN, or pass
--with-token to read the token from standard input.`,
		Examples: []string{
			"hostwolf login",
			"hostwolf login apps",
			"echo \"$HOSTWOLF_GAMES_TOKEN\" | hostwolf login games --with-token",
		},
		Flags: func(f *flagSet) {
			f.Bool("with-token", false, "Read the token from standard input instead of prompting")
		},
		Run: func(c *Ctx) error {
			products := []*Product{productApps, productGames}
			if c.Arg(0) != "" {
				p := productByName(c.Arg(0))
				if p == nil {
					return usagef("unknown product %q: use apps or games", c.Arg(0))
				}
				products = []*Product{p}
			}
			if c.Bool("with-token") && len(products) != 1 {
				return usagef("--with-token needs a product: hostwolf login apps --with-token")
			}
			cfg, err := loadConfig(c.Env)
			if err != nil {
				return err
			}
			saved := 0
			for _, p := range products {
				var token string
				switch {
				case c.String("token") != "":
					token = c.String("token")
				case c.Bool("with-token") || !c.Env.StdinIsTerminal:
					b := make([]byte, 0, 256)
					buf := make([]byte, 256)
					for {
						n, err := c.Env.Stdin.Read(buf)
						b = append(b, buf[:n]...)
						if err != nil || len(b) > 8192 {
							break
						}
					}
					token = strings.TrimSpace(string(b))
				default:
					c.Info("%s. %s", p.Name, p.TokenHelp)
					t, err := c.Env.ReadSecret(fmt.Sprintf("Paste your %s token (input is hidden, Enter to skip): ", p.Name))
					if err != nil {
						return err
					}
					token = strings.TrimSpace(t)
				}
				if token == "" {
					if len(products) == 1 {
						return &ExitError{Code: exitUsage, Msg: "Error: no token given."}
					}
					c.Info("Skipped %s.", p.Name)
					continue
				}
				base := c.Env.Getenv(p.URLEnv)
				if base == "" {
					base = p.DefaultURL
				}
				cl := newClient(p, base, token)
				who, err := whoAmI(cl)
				if err != nil {
					var ae *APIError
					if errors.As(err, &ae) && ae.Status == 401 {
						return &ExitError{Code: exitAuth, Msg: fmt.Sprintf("Error: %s did not accept that token, so it was not saved. %s", p.Name, p.TokenHelp)}
					}
					return err
				}
				s := &Saved{Token: token, Account: who, SavedAt: time.Now().UTC().Format(time.RFC3339)}
				if base != p.DefaultURL {
					s.URL = base
				}
				cfg.set(p, s)
				saved++
				c.Info("Signed in to %s as %s.", p.Name, who)
			}
			if saved == 0 {
				return nil
			}
			path, err := saveConfig(c.Env, cfg)
			if err != nil {
				return err
			}
			c.Info("Saved to %s", path)
			return nil
		},
	}
}

func logoutCmd() *Command {
	return &Command{
		Name: "logout", Short: "Forget a saved token", Args: "[apps|games]", MaxArgs: 1,
		Long: "Without a product, forgets both. The token itself stays valid: revoke it in the console or panel if it leaked.",
		Run: func(c *Ctx) error {
			cfg, err := loadConfig(c.Env)
			if err != nil {
				return err
			}
			products := []*Product{productApps, productGames}
			if c.Arg(0) != "" {
				p := productByName(c.Arg(0))
				if p == nil {
					return usagef("unknown product %q: use apps or games", c.Arg(0))
				}
				products = []*Product{p}
			}
			for _, p := range products {
				if cfg.get(p) != nil {
					cfg.set(p, nil)
					c.Info("Signed out of %s.", p.Name)
				}
			}
			_, err = saveConfig(c.Env, cfg)
			return err
		},
	}
}

func whoamiCmd() *Command {
	return &Command{
		Name: "whoami", Aliases: []string{"status"}, Short: "Show which accounts the CLI is signed in to", MaxArgs: 0,
		Run: func(c *Ctx) error {
			type row struct {
				Product  string `json:"product"`
				SignedIn bool   `json:"signed_in"`
				Account  string `json:"account,omitempty"`
				Source   string `json:"source,omitempty"`
				Error    string `json:"error,omitempty"`
			}
			var rows []row
			for _, p := range []*Product{productApps, productGames} {
				r := row{Product: p.Key}
				cl, err := c.client(p)
				if err != nil {
					rows = append(rows, r)
					continue
				}
				r.Source = tokenSource(c, p)
				who, err := whoAmI(cl)
				if err != nil {
					r.Error = err.Error()
				} else {
					r.SignedIn, r.Account = true, who
				}
				rows = append(rows, r)
			}
			// A saved token that is refused is a failure, so a script can tell.
			var failed error
			for _, r := range rows {
				if r.Error != "" {
					failed = &ExitError{Code: exitAuth, Msg: "A saved token was not accepted; see above."}
				}
			}
			if c.JSON {
				if err := printJSON(c, rows); err != nil {
					return err
				}
				return failed
			}
			for _, r := range rows {
				p := productByName(r.Product)
				switch {
				case r.SignedIn:
					c.Printf("%-15s %s (token from %s)\n", p.Name+":", r.Account, r.Source)
				case r.Error != "":
					c.Printf("%-15s token from %s does not work: %s\n", p.Name+":", r.Source, r.Error)
				default:
					c.Printf("%-15s not signed in (hostwolf login %s)\n", p.Name+":", p.Key)
				}
			}
			return failed
		},
	}
}

func tokenSource(c *Ctx, p *Product) string {
	if c.String("token") != "" {
		return "--token"
	}
	for _, k := range p.TokenEnv {
		if c.Env.Getenv(k) != "" {
			return k
		}
	}
	return "saved login"
}
