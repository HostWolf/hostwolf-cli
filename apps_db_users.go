package main

// Extra database users: hostwolf apps databases users list|create|delete|rotate-password.
// The password of a new or rotated user is in the API's answer only: it is printed once. A refusal is printed in
// the API's words (dbOpError) and nothing is changed.

func printUserSecret(c *Ctx, r any, what string) {
	u, _ := field(r, "user").(map[string]any)
	c.Println(firstNonEmpty(str(r, "message"), what))
	kv(c, "User", str(u, "name"), "Role", str(u, "role"), "Password", str(u, "password"), "Operation", str(r, "operation_id"))
	c.Println("The password is shown once: it cannot be read again. Save it now (a lost one is replaced with 'users rotate-password').")
	c.Println("Host, port and database name are the same as the main login: hostwolf apps databases connection <database>")
}

func dbUsersCmd() *Command {
	idem := func(f *flagSet) {
		f.String("idempotency-key", "", "Reuse on retries so the same call is never done twice")
	}
	idemKey := func(c *Ctx) map[string]string {
		return map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}
	}
	return &Command{
		Name: "users", Aliases: []string{"user"}, Short: "Extra logins of a database, each with a role: list, create, delete, rotate-password", Default: "list",
		Long: `A database can have extra users next to its main login, for example a read-only one for reporting or a
read-write one for a single app. Roles: read_only (read everything, change nothing), read_write (read and change
data, not the structure) and admin (everything in this database, no superuser). The password of a new user and of
a rotated one is printed once and never shown again. Users survive failover, moves and restores.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List the extra users of a database", Args: "<database>", MinArgs: 1, MaxArgs: 1,
				Examples: []string{"hostwolf apps databases users list shop-db"},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					db, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					d, err := cl.Get("/managed-databases/"+pe(str(db, "uuid"))+"/users", nil)
					if err != nil {
						return dbOpError(err)
					}
					if c.JSON {
						return printJSON(c, d)
					}
					users := list(field(d, "users"))
					rows := make([][]string, 0, len(users))
					for _, u := range users {
						rows = append(rows, []string{str(u, "name"), str(u, "role"), str(u, "status"), str(u, "created_at")})
					}
					table(c, []string{"NAME", "ROLE", "STATUS", "CREATED"}, rows)
					c.Printf("%d of %v users (the main login is not counted).\n", len(users), firstNonNil(field(d, "limit"), "?"))
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"add"}, Short: "Add an extra user (the password is shown once)", Args: "<database> <name>", MinArgs: 2, MaxArgs: 2,
				Long: `Adds a login with a generated password. The name is 3 to 32 characters: lowercase letters, digits and
underscores, starting with a letter. --role is read_only, read_write or admin. The password is printed once.`,
				Examples: []string{"hostwolf apps databases users create shop-db reporting --role read_only"},
				Flags: func(f *flagSet) {
					f.String("role", "", "read_only, read_write or admin (required)")
					idem(f)
				},
				Run: func(c *Ctx) error {
					role := c.String("role")
					if role == "" {
						return usagef("--role is required: read_only, read_write or admin")
					}
					cl, err := c.apps()
					if err != nil {
						return err
					}
					db, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/users", Body: map[string]any{"name": c.Arg(1), "role": role}, Headers: idemKey(c), Idempotent: true})
					if err != nil {
						return dbOpError(err)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					printUserSecret(c, r.Data, "The user is being created.")
					c.Printf("It works when 'hostwolf apps databases users list %s' shows it as ready.\n", str(db, "uuid"))
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm", "remove"}, Short: "Delete an extra user (its connections are closed; --confirm to go ahead)", Args: "<database> <name>", MinArgs: 2, MaxArgs: 2,
				Examples: []string{"hostwolf apps databases users delete shop-db reporting --confirm"},
				Flags: func(f *flagSet) {
					confirmFlag(f, "Delete the user")
					idem(f)
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					db, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						return &ExitError{Code: exitConfirm, Msg: "Not done: this would delete the user " + c.Arg(1) + " of " + firstNonEmpty(str(db, "name"), str(db, "uuid")) + " and close its connections; apps that log in with it stop connecting.\nRun the same command again with --confirm to go ahead."}
					}
					r, err := cl.Do(Req{Method: "DELETE", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/users/" + pe(c.Arg(1)), Headers: idemKey(c), Idempotent: true})
					if err != nil {
						return dbOpError(err)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Println(firstNonEmpty(str(r.Data, "message"), "The user is being deleted."))
					kv(c, "Operation", str(r.Data, "operation_id"))
					return nil
				},
			},
			{
				Name: "rotate-password", Aliases: []string{"reset-password"}, Short: "Give an extra user a new password (shown once; --confirm to go ahead)", Args: "<database> <name>", MinArgs: 2, MaxArgs: 2,
				Long:     `Changes the password of one extra user. The old password stops working; the new one is printed once and never shown again.`,
				Examples: []string{"hostwolf apps databases users rotate-password shop-db reporting --confirm"},
				Flags: func(f *flagSet) {
					confirmFlag(f, "Change the password")
					idem(f)
				},
				Run: func(c *Ctx) error {
					cl, err := c.apps()
					if err != nil {
						return err
					}
					db, err := resolveDB(cl, c.Arg(0))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						return &ExitError{Code: exitConfirm, Msg: "Not done: this would change the password of the user " + c.Arg(1) + " of " + firstNonEmpty(str(db, "name"), str(db, "uuid")) + ". Apps that use the old password stop connecting until you update them.\nRun the same command again with --confirm to go ahead."}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/managed-databases/" + pe(str(db, "uuid")) + "/users/" + pe(c.Arg(1)) + "/rotate-password", Body: map[string]any{"confirm": true}, Headers: idemKey(c), Idempotent: true})
					if err != nil {
						return dbOpError(err)
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					printUserSecret(c, r.Data, "The password is being changed.")
					return nil
				},
			},
		},
	}
}
