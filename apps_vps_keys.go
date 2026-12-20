package main

import (
	"fmt"
	"strings"
)

// ---- SSH keys of a running VPS ------------------------------------------------------------

func appsVPSKeysCmd() *Command {
	return &Command{
		Name: "keys", Aliases: []string{"ssh-keys", "key"}, Short: "Show, add and remove the SSH keys of a VPS", Default: "list",
		Long: `The SSH keys that can sign in to the VPS as root. 'list' shows the keys Hostwolf
knows with their state, and 'other' keys that were put on the VPS without
Hostwolf. 'add' writes a saved team key (--key) or a key from a file; a key is
shown as present only when the VPS itself lists it afterwards. 'remove' takes a
key off by its fingerprint (SHA256:...). 'refresh' asks the VPS to read its keys
again, for example after an order was built or after an answer that said to
try again. Everyone on the team can list; only owners and admins change keys.`,
		Examples: []string{
			"hostwolf apps vps keys list my-vps",
			"hostwolf apps vps keys add my-vps --key laptop",
			"hostwolf apps vps keys add my-vps --public-key-file ~/.ssh/id_ed25519.pub --save-as laptop",
			"hostwolf apps vps keys remove my-vps SHA256:abc... --yes",
		},
		Sub: []*Command{appsVPSKeysListCmd(), appsVPSKeysAddCmd(), appsVPSKeysRemoveCmd(), appsVPSKeysRefreshCmd()},
	}
}

func vpsKeysPath(v any, rest string) string {
	return "/hostwolf/vps/" + pe(str(v, "uuid")) + "/ssh-keys" + rest
}

// fingerprintPart writes a fingerprint the way the API wants it in a path: + becomes -, / becomes _.
func fingerprintPart(fp string) string {
	return pe(strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimSpace(fp)))
}

func appsVPSKeysListCmd() *Command {
	return &Command{
		Name: "list", Aliases: []string{"ls", "show"}, Short: "Show the SSH keys of a VPS", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Examples: []string{"hostwolf apps vps keys list my-vps", "hostwolf apps vps keys my-vps --json"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get(vpsKeysPath(v, ""), nil)
			if err != nil {
				return sshKeyError(err, v)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			printVPSKeys(c, d)
			return nil
		},
	}
}

func appsVPSKeysRefreshCmd() *Command {
	return &Command{
		Name: "refresh", Aliases: []string{"sync"}, Short: "Ask the VPS to read its keys and bring the list in line", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Long: `Changes nothing on the VPS. A pending key it lists becomes present, one it does
not list becomes failed. Use it after an order was built or after an answer that
said to try again. Owners and admins only.`,
		Examples: []string{"hostwolf apps vps keys refresh my-vps"},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: vpsKeysPath(v, "/refresh"), Idempotent: true})
			if err != nil {
				return sshKeyError(err, v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			printVPSKeys(c, r.Data)
			return nil
		},
	}
}

func appsVPSKeysAddCmd() *Command {
	return &Command{
		Name: "add", Short: "Add a saved team key or a key from a file to a VPS", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Long: `Writes one key to /root/.ssh/authorized_keys of the VPS (password login stays
off). Name a saved team key with --key (its name or id, see 'hostwolf apps
ssh-keys list'), or pass a public key with --public-key-file or --public-key.
--save-as NAME also keeps a key from a file in the team's saved keys. A key that
is on the VPS already is left alone. The VPS reads its keys back: the command
succeeds only when the VPS lists the key, and otherwise says why it does not.
Only owners and admins can add keys.`,
		Examples: []string{
			"hostwolf apps vps keys add my-vps --key laptop",
			"hostwolf apps vps keys add my-vps --public-key-file ~/.ssh/id_ed25519.pub --save-as laptop",
		},
		Flags: func(f *flagSet) {
			f.String("key", "", "A saved team key: its name or id")
			f.String("public-key-file", "", "File with one public key (a .pub file)")
			f.String("public-key", "", "The public key line itself")
			f.String("save-as", "", "Also save the key from the file under this name in the team's keys")
		},
		Run: func(c *Ctx) error {
			ref := strings.TrimSpace(c.String("key"))
			saveAs := strings.TrimSpace(c.String("save-as"))
			fromText := strings.TrimSpace(c.String("public-key-file")) != "" || strings.TrimSpace(c.String("public-key")) != ""
			if (ref == "") == (!fromText) {
				return usagef("pass --key NAME (a saved team key) or --public-key-file FILE, and not both")
			}
			if saveAs != "" && ref != "" {
				return usagef("--save-as is for a key from a file; --key already names a saved key")
			}
			if len([]rune(saveAs)) > 64 {
				return usagef("--save-as must be at most 64 characters")
			}
			var pasted string
			if fromText {
				k, err := publicKeyFromFlags(c)
				if err != nil {
					return err
				}
				pasted = k
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			body := map[string]any{}
			var saved any
			if ref != "" {
				saved, err = resolveTeamSSHKey(cl, ref)
				if err != nil {
					return err
				}
				body["key_id"] = saved.(map[string]any)["id"]
			} else {
				body["public_key"] = pasted
				if saveAs != "" {
					body["name"], body["save_to_library"] = saveAs, true
				}
			}
			r, err := cl.Do(Req{Method: "POST", Path: vpsKeysPath(v, ""), Body: body, Idempotent: true})
			if err != nil {
				return sshKeyError(err, v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			printVPSKeys(c, r.Data)
			// The key is added only when the VPS lists it.
			var mine any
			for _, k := range list(field(r.Data, "keys")) {
				if (saved != nil && str(k, "key_id") == str(saved, "id")) || (pasted != "" && keyBlob(str(k, "public_key")) == keyBlob(pasted)) {
					mine = k
				}
			}
			switch {
			case mine == nil:
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the answer does not list the key you added. Check: hostwolf apps vps keys list %s", str(v, "uuid"))}
			case str(mine, "state") == "present":
				c.Printf("The key %s is on %s.\n", firstNonEmpty(str(mine, "name"), str(mine, "comment"), str(mine, "fingerprint")), vpsLabel(v))
				return nil
			case str(mine, "state") == "pending":
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("The key is recorded but the VPS has not listed it yet (pending). Check with: hostwolf apps vps keys refresh %s", str(v, "uuid"))}
			}
			return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the key is %s on %s: %s", str(mine, "state"), vpsLabel(v), firstNonEmpty(str(mine, "error"), "the VPS does not list it"))}
		},
	}
}

func appsVPSKeysRemoveCmd() *Command {
	return &Command{
		Name: "remove", Aliases: []string{"rm", "delete"}, Short: "Remove a key from a VPS by its fingerprint (asks first; --yes to skip)", Args: "<vps> <fingerprint>", MinArgs: 2, MaxArgs: 2,
		Long: `Takes the key with this fingerprint (SHA256:..., from 'hostwolf apps vps keys
list': keys or other) off the VPS. If it is the key you sign in with, you lose
access with it, so keep another key that works. The last key is never removed (the
API answers last_key). The VPS reads its keys back: a key it still lists stays
shown with the reason.

Without --yes the command asks on a terminal; without a terminal (or with
--json) it only says what it would do and exits with code 3.`,
		Examples: []string{"hostwolf apps vps keys remove my-vps SHA256:abc... --yes"},
		Flags: func(f *flagSet) {
			f.Bool("yes", false, "Do not ask; go ahead")
			f.Bool("confirm", false, "Same as --yes")
		},
		Run: func(c *Ctx) error {
			fp := strings.TrimSpace(c.Arg(1))
			if !strings.HasPrefix(fp, "SHA256:") || len(fp) < 12 {
				return usagef("<fingerprint> must be like SHA256:abc... (see 'hostwolf apps vps keys list <vps>')")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			what := fmt.Sprintf("remove the SSH key %s from VPS %s. If it is the key you sign in with, you lose access with it (the last key is never removed)", fp, vpsLabel(v))
			if err := askYes(c, what); err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "DELETE", Path: vpsKeysPath(v, "/"+fingerprintPart(fp)), Idempotent: true})
			if err != nil {
				return sshKeyError(err, v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			printVPSKeys(c, r.Data)
			for _, k := range list(field(r.Data, "keys")) {
				if str(k, "fingerprint") == fp {
					return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: the VPS still lists the key: %s", firstNonEmpty(str(k, "error"), "removing it did not finish"))}
				}
			}
			for _, k := range list(field(r.Data, "other")) {
				if str(k, "fingerprint") == fp {
					return &ExitError{Code: exitError, Msg: "Error: the VPS still lists the key after the removal. Try again, or check with: hostwolf apps vps keys refresh " + str(v, "uuid")}
				}
			}
			c.Printf("Removed the key %s from %s.\n", fp, vpsLabel(v))
			return nil
		},
	}
}

// keyBlob is the base64 part of an OpenSSH public key line: the same key with another comment has the same blob.
func keyBlob(line string) string {
	f := strings.Fields(line)
	if len(f) >= 2 {
		return f[1]
	}
	return line
}

// printVPSKeys shows the keys of a VPS, then the ones it has without Hostwolf and why a key failed.
func printVPSKeys(c *Ctx, d any) {
	var rows [][]string
	var notes []string
	for _, k := range list(field(d, "keys")) {
		rows = append(rows, []string{str(k, "fingerprint"), firstNonEmpty(str(k, "name"), "-"), str(k, "source"), str(k, "state"), firstNonEmpty(str(k, "comment"), "-")})
		if e := str(k, "error"); e != "" {
			notes = append(notes, fmt.Sprintf("%s: %s", str(k, "fingerprint"), e))
		}
	}
	for _, k := range list(field(d, "other")) {
		rows = append(rows, []string{str(k, "fingerprint"), "-", "other", "present", firstNonEmpty(str(k, "comment"), "-")})
	}
	table(c, []string{"FINGERPRINT", "NAME", "SOURCE", "STATE", "COMMENT"}, rows)
	for _, n := range notes {
		c.Printf("  %s\n", n)
	}
	if at := str(d, "checked_at"); at != "" {
		c.Printf("The VPS last listed its keys at %s.\n", at)
	} else if len(rows) > 0 {
		c.Printf("The VPS has not listed its keys yet: hostwolf apps vps keys refresh\n")
	}
}
