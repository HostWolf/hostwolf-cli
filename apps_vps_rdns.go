package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// ---- VPS reverse DNS --------------------------------------------------------------------

func appsVPSRdnsCmd() *Command {
	return &Command{
		Name: "rdns", Aliases: []string{"ptr"}, Short: "Show, set or clear the reverse DNS (PTR) names of a VPS's addresses", Default: "list",
		Long: `Reverse DNS (PTR) is the name one of the VPS's IP addresses resolves to: what
mail servers and some networks judge an address by. A custom name needs the A
(IPv4) or AAAA (IPv6) record of that name to point to the address already, so
create it at your DNS host first. 'list' shows every address with its current
and default name; 'clear' gives an address its default name back. Only team
owners and admins can set or clear a name.`,
		Examples: []string{
			"hostwolf apps vps rdns list my-vps",
			"hostwolf apps vps rdns set my-vps 203.0.113.12 mail.example.com",
			"hostwolf apps vps rdns clear my-vps 203.0.113.12",
		},
		Sub: []*Command{appsVPSRdnsListCmd(), appsVPSRdnsSetCmd(), appsVPSRdnsClearCmd()},
	}
}

func appsVPSRdnsListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls", "show"}, Short: "Show every address of a VPS with its reverse DNS name", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps vps rdns list my-vps", "hostwolf apps vps rdns my-vps --json"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get(rdnsPath(v), nil)
			if err != nil {
				return rdnsError(err, v)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, rec := range list(field(d, "records")) {
				rows = append(rows, []string{str(rec, "ip"), ipFamilyText(rec), firstNonEmpty(str(rec, "hostname"), "-"), firstNonEmpty(str(rec, "default"), "-"),
					map[bool]string{true: "yes", false: "no"}[boolean(rec, "custom")]})
			}
			table(c, []string{"IP", "FAMILY", "HOSTNAME", "DEFAULT", "CUSTOM"}, rows)
			return nil
		},
	}
}

func appsVPSRdnsSetCmd() *Command {
	return &Command{
		Name: "set", Short: "Set the reverse DNS name of one VPS address (the name must already resolve to it)", Args: "<vps> <ip> <hostname>", MinArgs: 3, MaxArgs: 3,
		Long: `The A (IPv4) or AAAA (IPv6) record of <hostname> must point to <ip> already;
otherwise nothing changes and the API says what the name resolves to. The name
is stored in lower case.`,
		Examples: []string{"hostwolf apps vps rdns set my-vps 203.0.113.12 mail.example.com"},
		Run: func(c *Ctx) error {
			ip, host := strings.TrimSpace(c.Arg(1)), rdnsHostname(c.Arg(2))
			if net.ParseIP(ip) == nil {
				return usagef("<ip> must be an IP address of the VPS, like 203.0.113.12 (see 'hostwolf apps vps rdns list <vps>')")
			}
			if !validRdnsHostname(host) {
				return usagef("<hostname> must be a fully qualified domain name of at most 253 characters, like mail.example.com")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PUT", Path: rdnsPath(v), Body: map[string]any{"ip": ip, "hostname": host}, Idempotent: true})
			if err != nil {
				return rdnsError(err, v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Reverse DNS of %s on %s is now %s.\n", ip, vpsLabel(v), host)
			c.Printf("Show every address with: hostwolf apps vps rdns list %s\n", str(v, "uuid"))
			return nil
		},
	}
}

func appsVPSRdnsClearCmd() *Command {
	return &Command{
		Name: "clear", Aliases: []string{"unset", "rm"}, Short: "Give a VPS address its default reverse DNS name back", Args: "<vps> <ip>", MinArgs: 2, MaxArgs: 2,
		Examples: []string{"hostwolf apps vps rdns clear my-vps 203.0.113.12"},
		Run: func(c *Ctx) error {
			ip := strings.TrimSpace(c.Arg(1))
			if net.ParseIP(ip) == nil {
				return usagef("<ip> must be an IP address of the VPS, like 203.0.113.12 (see 'hostwolf apps vps rdns list <vps>')")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "DELETE", Path: rdnsPath(v), Query: url.Values{"ip": {ip}}, Idempotent: true})
			if err != nil {
				return rdnsError(err, v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			name := "(none)"
			for _, rec := range list(field(r.Data, "records")) {
				if str(rec, "ip") == ip {
					name = firstNonEmpty(str(rec, "hostname"), "(none)")
				}
			}
			c.Printf("Reverse DNS of %s on %s is back to its default, %s.\n", ip, vpsLabel(v), name)
			return nil
		},
	}
}

func rdnsPath(v any) string { return "/hostwolf/vps/" + pe(str(v, "uuid")) + "/rdns" }

// ipFamilyText names the address family of a record (4 or 6).
func ipFamilyText(rec any) string {
	if str(rec, "family") == "6" {
		return "IPv6"
	}
	return "IPv4"
}

// rdnsHostname is the name as it is sent and stored: lower case, without the final dot.
func rdnsHostname(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

var hostnameLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validRdnsHostname tells a fully qualified domain name of at most 253 characters
// (letters, digits, dots and dashes; no underscore) from anything else.
func validRdnsHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !hostnameLabelRe.MatchString(label) {
			return false
		}
	}
	return true
}

// rdnsError turns the reverse DNS API errors into a next step.
func rdnsError(err error, v any) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch apiCode(ae) {
	case "rdns_forward_mismatch":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nCreate the A (IPv4) or AAAA (IPv6) record for the name at your DNS host first, pointing it at the address, then run the same command again.", firstNonEmpty(ae.Message, "the name does not resolve to the address"))}
	}
	if ae.Status == 403 {
		return &ExitError{Code: exitError, Msg: "Error: " + firstNonEmpty(ae.Message, "Only team owners and admins can change reverse DNS.")}
	}
	return vpsError(err, v)
}
