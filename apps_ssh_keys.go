package main

import (
	"errors"
	"fmt"
	"strings"
)

// ---- The team's SSH-key library -----------------------------------------------------------

func appsSSHKeysCmd() *Command {
	return &Command{
		Name: "ssh-keys", Aliases: []string{"ssh-key"}, Short: "The team's saved SSH keys, to pick when ordering a VPS or adding a key to one", Default: "list",
		Long: `The team keeps named SSH public keys, so a key is saved once and picked by name:
'hostwolf apps vps create --ssh-key NAME' installs it on a new VPS, and
'hostwolf apps vps keys add <vps> --key NAME' adds it to a VPS that runs.
Everyone on the team can list the keys; only owners and admins add or delete
them. Deleting a key here never touches a VPS that already has it: remove it
there with 'hostwolf apps vps keys remove'.`,
		Examples: []string{
			"hostwolf apps ssh-keys list",
			"hostwolf apps ssh-keys add --name laptop --public-key-file ~/.ssh/id_ed25519.pub",
			"hostwolf apps ssh-keys delete laptop --yes",
		},
		Sub: []*Command{appsSSHKeysListCmd(), appsSSHKeysAddCmd(), appsSSHKeysDeleteCmd()},
	}
}

func appsSSHKeysListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls"}, Short: "List the team's saved SSH keys", MaxArgs: 0,
		Examples: []string{"hostwolf apps ssh-keys list", "hostwolf apps ssh-keys --json"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/ssh-keys", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var rows [][]string
			for _, k := range list(field(d, "keys")) {
				rows = append(rows, []string{str(k, "id"), str(k, "name"), str(k, "fingerprint"), firstNonEmpty(str(k, "comment"), "-"), firstNonEmpty(str(k, "created_by.name"), "-")})
			}
			table(c, []string{"ID", "NAME", "FINGERPRINT", "COMMENT", "ADDED BY"}, rows)
			return nil
		},
	}
}

func appsSSHKeysAddCmd() *Command {
	return &Command{
		Name: "add", Aliases: []string{"create", "save"}, Short: "Save a public key under a name (changes no VPS)", MaxArgs: 0,
		Long: `Saves one OpenSSH public key (ed25519, RSA of at least 2048 bits or ECDSA) under
a name that is unique in the team. A team keeps at most 50 keys. Pass the key as
a file (--public-key-file, a .pub file) or as text (--public-key). Adding a key
here changes no VPS. Only owners and admins can add keys.`,
		Examples: []string{
			"hostwolf apps ssh-keys add --name laptop --public-key-file ~/.ssh/id_ed25519.pub",
			`hostwolf apps ssh-keys add --name ci --public-key "ssh-ed25519 AAAA... ci@build"`,
		},
		Flags: func(f *flagSet) {
			f.String("name", "", "Name of the key, 1-64 characters, unique in the team")
			f.String("public-key-file", "", "File with the public key (a .pub file)")
			f.String("public-key", "", "The public key line itself")
		},
		Run: func(c *Ctx) error {
			name := strings.TrimSpace(c.String("name"))
			if name == "" {
				return usagef("--name is required")
			}
			if len([]rune(name)) > 64 {
				return usagef("--name must be at most 64 characters")
			}
			key, err := publicKeyFromFlags(c)
			if err != nil {
				return err
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/ssh-keys", Body: map[string]any{"name": name, "public_key": key}})
			if err != nil {
				return sshKeyError(err, nil)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			k := field(r.Data, "key")
			c.Printf("Saved the key %s (id %s, %s).\n", firstNonEmpty(str(k, "name"), name), str(k, "id"), str(k, "fingerprint"))
			c.Printf("Use it with: hostwolf apps vps create --ssh-key %s ...   or   hostwolf apps vps keys add <vps> --key %s\n", firstNonEmpty(str(k, "name"), name), firstNonEmpty(str(k, "name"), name))
			return nil
		},
	}
}

func appsSSHKeysDeleteCmd() *Command {
	return &Command{
		Name: "delete", Aliases: []string{"rm", "remove"}, Short: "Delete a saved key (asks first; --yes to skip). VPSes that have it keep it", Args: "<id|name>", MinArgs: 1, MaxArgs: 1,
		Long: `Removes a key from the team's saved keys. A VPS that already has the key keeps
it: remove it there with 'hostwolf apps vps keys remove <vps> <fingerprint>'.
Without --yes the command asks on a terminal; without a terminal (or with
--json) it only says what it would do and exits with code 3.`,
		Examples: []string{"hostwolf apps ssh-keys delete laptop", "hostwolf apps ssh-keys delete 7 --yes"},
		Flags: func(f *flagSet) {
			f.Bool("yes", false, "Do not ask; go ahead")
			f.Bool("confirm", false, "Same as --yes")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			k, err := resolveTeamSSHKey(cl, c.Arg(0))
			if err != nil {
				return err
			}
			what := fmt.Sprintf("delete the saved SSH key %s (id %s) from the team. VPSes that have it keep it", str(k, "name"), str(k, "id"))
			if err := askYes(c, what); err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "DELETE", Path: "/hostwolf/ssh-keys/" + pe(str(k, "id")), Idempotent: true})
			if err != nil {
				return sshKeyError(err, nil)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Deleted the saved key %s. VPSes that have it keep it; remove it there with: hostwolf apps vps keys remove <vps> %s\n", str(k, "name"), str(k, "fingerprint"))
			return nil
		},
	}
}

// resolveTeamSSHKey finds a saved key by id or by name (exact first, then ignoring case). A name two keys share is refused.
func resolveTeamSSHKey(cl *Client, ref string) (any, error) {
	ref = strings.TrimSpace(ref)
	d, err := cl.Get("/hostwolf/ssh-keys", nil)
	if err != nil {
		return nil, err
	}
	keys := list(field(d, "keys"))
	for _, pass := range []func(k any) bool{
		func(k any) bool { return str(k, "name") == ref },
		func(k any) bool { return strings.EqualFold(str(k, "name"), ref) },
		func(k any) bool { return str(k, "id") == ref && isNumber(ref) },
	} {
		var hits []any
		for _, k := range keys {
			if pass(k) {
				hits = append(hits, k)
			}
		}
		if len(hits) == 1 {
			return hits[0], nil
		}
		if len(hits) > 1 {
			var found []string
			for _, k := range hits {
				found = append(found, fmt.Sprintf("%s (id %s)", str(k, "name"), str(k, "id")))
			}
			return nil, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %d saved SSH keys match %q: %s. Use the id.", len(hits), ref, strings.Join(found, ", "))}
		}
	}
	var names []string
	for _, k := range keys {
		names = append(names, str(k, "name"))
	}
	hint := "The team has no saved keys yet: hostwolf apps ssh-keys add --name NAME --public-key-file FILE"
	if len(names) > 0 {
		hint = "Saved keys: " + strings.Join(names, ", ")
	}
	return nil, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: no saved SSH key %q. %s", ref, hint)}
}

// publicKeyFromFlags reads the one public key given with --public-key-file or --public-key.
func publicKeyFromFlags(c *Ctx) (string, error) {
	file, text := strings.TrimSpace(c.String("public-key-file")), strings.TrimSpace(c.String("public-key"))
	if (file == "") == (text == "") {
		return "", usagef("pass the key with --public-key-file (a .pub file) or --public-key (the key line), and not both")
	}
	if file != "" {
		keys, err := readSSHPublicKeys([]string{file})
		if err != nil {
			return "", err
		}
		if len(keys) != 1 {
			return "", usagef("%s holds %d keys; pass a file with exactly one public key", file, len(keys))
		}
		return keys[0], nil
	}
	if strings.Contains(text, "PRIVATE KEY") {
		return "", usagef("--public-key looks like a private key. Pass the public key")
	}
	if strings.ContainsAny(text, "\r\n") || !(strings.HasPrefix(text, "ssh-") || strings.HasPrefix(text, "ecdsa-") || strings.HasPrefix(text, "sk-")) {
		return "", usagef("--public-key must be one OpenSSH public key line, like \"ssh-ed25519 AAAA... you@host\"")
	}
	return text, nil
}

// sshKeyError turns the SSH key API errors into a next step. v is the VPS, or nil for the team's keys.
func sshKeyError(err error, v any) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return err
	}
	msg := firstNonEmpty(ae.Message, "the request was refused")
	who := "the VPS"
	if v != nil {
		who = vpsLabel(v)
	}
	switch apiCode(ae) {
	case "last_key":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s must keep at least one key, or nobody could sign in. Add another key first: hostwolf apps vps keys add <vps> --key NAME", msg, who)}
	case "bad_key":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nThe VPS did not accept the key. Use one OpenSSH public key: ed25519, ECDSA or RSA of at least 2048 bits.", msg)}
	case "not_ready":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s is not built yet. Wait until its status is ready (hostwolf apps vps get), then run the command again.", msg, who)}
	case "agent_offline", "agent_too_old", "timeout":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\n%s did not answer in time. Nothing was changed that you can rely on: run 'hostwolf apps vps keys refresh' to read what it has.", msg, who)}
	case "abuse_suspended":
		return &ExitError{Code: exitError, Msg: "Error: " + msg}
	}
	if v != nil {
		if ae.Status == 503 {
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: %s\nTry again in a minute. A key written just now stays pending; 'hostwolf apps vps keys refresh %s' tells whether it arrived.", msg, str(v, "uuid"))}
		}
		if ae.Status == 403 {
			return &ExitError{Code: exitError, Msg: "Error: " + firstNonEmpty(ae.Message, "Only team owners and admins can change the SSH keys of a VPS.")}
		}
		return vpsError(err, v)
	}
	if ae.Status == 403 {
		return &ExitError{Code: exitError, Msg: "Error: " + firstNonEmpty(ae.Message, "Only team owners and admins can change the SSH keys.")}
	}
	return err
}
