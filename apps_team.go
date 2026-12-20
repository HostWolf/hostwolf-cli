package main

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	teamRoles       = []string{"member", "admin", "owner"}
	teamMemberRoles = []string{"member", "admin", "owner"}
	emailRe         = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

func inList(v string, items []string) bool {
	for _, i := range items {
		if i == v {
			return true
		}
	}
	return false
}

func appsTeamCmd() *Command {
	return &Command{
		Name: "team", Aliases: []string{"account"}, Short: "Your team: credit balance, members, invitations and API tokens", Default: "show",
		Long: `With no subcommand, shows the team and its account credit balance if it pays from credit.
Members, invitations and tokens are managed by team owners and admins.`,
		Sub: []*Command{appsTeamShowCmd(), appsTeamRenameCmd(), appsTeamMembersCmd(), appsTeamInvitationsCmd(), appsTeamTokensCmd(), accountExportCmd()},
	}
}

func appsTeamShowCmd() *Command {
	return &Command{
		Name: "show", Short: "Show your team, with its account credit balance if it pays from credit", MaxArgs: 0,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			t, err := cl.Get("/team", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, t)
			}
			kv(c, "Team", str(t, "name"), "ID", str(t, "id"))
			if d := str(t, "description"); d != "" {
				c.Printf("%s\n", d)
			}
			if cr := field(t, "account_credit"); cr != nil {
				c.Println()
				printCredit(c, cr)
			}
			return nil
		},
	}
}

func appsTeamRenameCmd() *Command {
	return &Command{
		Name: "rename", Short: "Change the team's name or description", MaxArgs: 0,
		Examples: []string{`hostwolf apps team rename --name "Acme Shop" --description "Production"`},
		Flags: func(f *flagSet) {
			f.String("name", "", "New team name (3-255 characters)")
			f.String("description", "", "New description (at most 255 characters; empty clears it)")
		},
		Run: func(c *Ctx) error {
			body := map[string]any{}
			if flagPassed(c, "name") {
				n := strings.TrimSpace(c.String("name"))
				if len([]rune(n)) < 3 || len([]rune(n)) > 255 {
					return usagef("--name must be 3 to 255 characters")
				}
				body["name"] = n
			}
			if flagPassed(c, "description") {
				d := strings.TrimSpace(c.String("description"))
				if len([]rune(d)) > 255 {
					return usagef("--description must be 255 characters or fewer")
				}
				if d == "" {
					body["description"] = nil
				} else {
					body["description"] = d
				}
			}
			if len(body) == 0 {
				return usagef("pass --name or --description (or both)")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			t, err := cl.Send("PATCH", "/team", body)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, t)
			}
			c.Printf("Team updated: %s\n", str(t, "name"))
			return nil
		},
	}
}

func appsTeamMembersCmd() *Command {
	return &Command{
		Name: "members", Short: "Team members: list, change a role, remove", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List the team's members", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/team/members", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, m := range list(d) {
						rows = append(rows, []string{str(m, "id"), str(m, "name"), str(m, "email"), firstNonEmpty(str(m, "role"), str(m, "pivot.role"))})
					}
					if len(rows) == 0 {
						c.Printf("No members.\n")
						return nil
					}
					table(c, []string{"ID", "NAME", "EMAIL", "ROLE"}, rows)
					return nil
				},
			},
			{
				Name: "role", Short: "Change a member's role (asks first; --yes to apply)", Args: "USER_ID ROLE", MinArgs: 2, MaxArgs: 2,
				Long: `ROLE is member, admin or owner. Only owners make
owners, you cannot change someone above your own role and the last owner cannot be
demoted. The member's team API tokens stop working. USER_ID is the ID column of "members list".`,
				Examples: []string{"hostwolf apps team members role 42 admin --yes"},
				Flags:    func(f *flagSet) { yesFlags(f, "Change the role") },
				Run: func(c *Ctx) error {
					id, err := teamUserID(c.Arg(0))
					if err != nil {
						return err
					}
					role := strings.ToLower(strings.TrimSpace(c.Arg(1)))
					if !inList(role, teamMemberRoles) {
						return usagef("ROLE must be member, admin or owner")
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not changed. Run the same command with --yes to make member " + id + " " + role + "."}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Send("PATCH", "/team/members/"+id, map[string]any{"role": role})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Member %s is now %s.\n", id, firstNonEmpty(str(d, "role"), role))
					return nil
				},
			},
			{
				Name: "remove", Aliases: []string{"rm"}, Short: "Remove a member from the team (asks first; --yes to remove)", Args: "USER_ID", MinArgs: 1, MaxArgs: 1,
				Long:  `The member's team API tokens stop working. The last owner cannot be removed.`,
				Flags: func(f *flagSet) { yesFlags(f, "Remove the member") },
				Run: func(c *Ctx) error {
					id, err := teamUserID(c.Arg(0))
					if err != nil {
						return err
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not removed. Run the same command with --yes to remove member " + id + " from the team."}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Send("DELETE", "/team/members/"+id, nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Member %s removed.\n", id)
					return nil
				},
			},
		},
	}
}

func teamUserID(s string) (string, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 {
		return "", usagef("USER_ID is the number in the ID column of \"hostwolf apps team members\"")
	}
	return strconv.Itoa(n), nil
}

func appsTeamInvitationsCmd() *Command {
	return &Command{
		Name: "invitations", Aliases: []string{"invites"}, Short: "Pending team invitations: list, invite, revoke", Default: "list",
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List pending invitations", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/team/invitations", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, i := range list(d) {
						rows = append(rows, []string{str(i, "uuid"), str(i, "email"), str(i, "role"), dateText(str(i, "created_at"))})
					}
					if len(rows) == 0 {
						c.Printf("No pending invitations.\n")
						return nil
					}
					table(c, []string{"INVITATION", "EMAIL", "ROLE", "SENT"}, rows)
					return nil
				},
			},
			{
				Name: "invite", Aliases: []string{"add", "create"}, Short: "Invite someone by email (asks first; --yes to send)", Args: "EMAIL", MinArgs: 1, MaxArgs: 1,
				Long: `Sends the invitation by email. ROLE (--role) is member (default), admin or owner.
Retrying with the same --idempotency-key returns the same invitation.`,
				Examples: []string{"hostwolf apps team invitations invite dev@example.com --role admin --yes"},
				Flags: func(f *flagSet) {
					f.String("role", "member", "member, admin or owner")
					f.String("idempotency-key", "", "Reuse on retries of the same invitation")
					yesFlags(f, "Send the invitation")
				},
				Run: func(c *Ctx) error {
					email := strings.TrimSpace(c.Arg(0))
					if !emailRe.MatchString(email) {
						return usagef("EMAIL must be an email address")
					}
					role := strings.ToLower(strings.TrimSpace(c.String("role")))
					if !inList(role, teamRoles) {
						return usagef("--role must be member, admin or owner")
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not sent. Run the same command with --yes to email an invitation to " + email + " as " + role + "."}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/team/invitations", Body: map[string]any{"email": email, "role": role},
						Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Invited %s as %s (invitation %s).\n", str(r.Data, "email"), str(r.Data, "role"), str(r.Data, "uuid"))
					return nil
				},
			},
			{
				Name: "revoke", Aliases: []string{"rm", "delete"}, Short: "Withdraw a pending invitation (asks first; --yes to revoke)", Args: "INVITATION", MinArgs: 1, MaxArgs: 1,
				Flags: func(f *flagSet) { yesFlags(f, "Revoke the invitation") },
				Run: func(c *Ctx) error {
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not revoked. Run the same command with --yes to withdraw this invitation."}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Send("DELETE", "/team/invitations/"+pe(c.Arg(0)), nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Invitation revoked.\n")
					return nil
				},
			},
		},
	}
}

func appsTeamTokensCmd() *Command {
	return &Command{
		Name: "tokens", Short: "The team's API tokens: list, revoke", Default: "list",
		Long: `Tokens are created in the console under Keys & Tokens; the secret is shown once there and never here.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List API tokens (never their secrets)", MaxArgs: 0,
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Get("/team/api-tokens", url.Values{})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, t := range list(d) {
						var abilities []string
						for _, a := range list(field(t, "abilities")) {
							if s, ok := a.(string); ok {
								abilities = append(abilities, s)
							}
						}
						rows = append(rows, []string{str(t, "id"), str(t, "name"), strings.Join(abilities, ","), firstNonEmpty(dateText(str(t, "last_used_at")), "never"), firstNonEmpty(dateText(str(t, "expires_at")), "never")})
					}
					if len(rows) == 0 {
						c.Printf("No API tokens.\n")
						return nil
					}
					table(c, []string{"ID", "NAME", "ABILITIES", "LAST USED", "EXPIRES"}, rows)
					return nil
				},
			},
			{
				Name: "revoke", Aliases: []string{"rm", "delete"}, Short: "Revoke an API token (asks first; --yes to revoke)", Args: "TOKEN_ID", MinArgs: 1, MaxArgs: 1,
				Long: `You can revoke your own tokens. The token you run this with must hold every permission of the token it revokes.
Revoking the token this command uses works, and ends your session with it.`,
				Flags: func(f *flagSet) { yesFlags(f, "Revoke the token") },
				Run: func(c *Ctx) error {
					id, err := teamUserID(c.Arg(0))
					if err != nil {
						return usagef("TOKEN_ID is the number in the ID column of \"hostwolf apps team tokens\"")
					}
					if !agreed(c) {
						return &ExitError{Code: exitConfirm, Msg: "Not revoked. Run the same command with --yes to revoke token " + id + "."}
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					d, err := cl.Send("DELETE", "/team/api-tokens/"+id, nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					c.Printf("Token %s revoked.\n", id)
					return nil
				},
			},
		},
	}
}

// appsWhoamiCmd: who the API token acts as (GET /me): the user, the team and role, and the token's abilities and expiry.
func appsWhoamiCmd() *Command {
	return &Command{
		Name: "whoami", Short: "Show who your API token acts as: user, team, role, abilities and expiry", MaxArgs: 0,
		Long: `Asks the API who the saved token (or HOSTWOLF_APPS_TOKEN) is: the user, the team and your role in it, and what the token may do.
Use it in a script to check that a token works. The token secret is never shown.`,
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/me", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			var abilities []string
			for _, a := range list(field(d, "token.abilities")) {
				if name, ok := a.(string); ok {
					abilities = append(abilities, name)
				}
			}
			expires, used := str(d, "token.expires_at"), str(d, "token.last_used_at")
			kv(c, "User", str(d, "user.name"), "Email", str(d, "user.email"),
				"Team", str(d, "team.name")+" ("+str(d, "team.id")+")", "Role", str(d, "team.role"),
				"Token", firstNonEmpty(str(d, "token.name"), "(unnamed)"), "Abilities", strings.Join(abilities, ", "),
				"Expires", firstNonEmpty(expires, "never"), "Last used", firstNonEmpty(used, "never"))
			return nil
		},
	}
}
