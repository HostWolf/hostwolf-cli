package main

import (
	"fmt"
)

// ---- copies of an app on other servers --------------------------------------------------

func appsCopiesCmd() *Command {
	return &Command{
		Name: "copies", Aliases: []string{"copy"}, Short: "Run an app on more than one of your app servers: list, add, remove", Default: "list",
		Long: `An app runs on the server it was created on. A copy runs the same app on another of
your app servers, in another city if you like, and Hostwolf shares the visitors between
the copies (people reach the nearest one). Adding a copy costs nothing by itself: it
uses a server you already have. Deploy the app afterwards to start the copy.

Files and volumes belong to each server; copies do not share them. Keep shared data in
a database.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "Show the servers an app runs on", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/destinations", nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					servers := serversByConsoleID(cl)
					var rows [][]string
					for _, dest := range list(d) {
						s := servers[str(dest, "server_uuid")]
						role := "copy"
						if boolean(dest, "is_primary") {
							role = "first server"
						}
						rows = append(rows, []string{firstNonEmpty(str(s, "name"), str(dest, "server_uuid")), firstNonEmpty(str(s, "city"), "-"), role})
					}
					table(c, []string{"SERVER", "CITY", "ROLE"}, rows)
					if len(rows) == 1 {
						c.Printf("\n%s runs on one server. Add a copy: hostwolf apps copies add %s <server>\n", str(a, "name"), str(a, "name"))
					}
					return nil
				},
			},
			{
				Name: "add", Short: "Run a copy of the app on another of your app servers (deploy afterwards)", Args: "<app> <server>", MinArgs: 2, MaxArgs: 2,
				Examples: []string{"hostwolf apps copies add my-app my-chicago-server", "hostwolf apps deploy my-app --follow"},
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					consoleID, name, err := appServerRef(cl, c.Arg(1))
					if err != nil {
						return err
					}
					dests, err := cl.Get("/servers/"+pe(consoleID)+"/destinations", nil)
					if err != nil {
						return err
					}
					first := list(dests)
					if len(first) == 0 {
						return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s is not ready to run apps yet. Try again in a minute.", name)}
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/applications/" + pe(str(a, "uuid")) + "/destinations", Body: map[string]any{"destination_uuid": str(first[0], "uuid")}})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("%s\nDeploy the app to start the copy: hostwolf apps deploy %s --follow\n", firstNonEmpty(str(r.Data, "message"), "Copy added."), str(a, "name"))
					return nil
				},
			},
			{
				Name: "remove", Aliases: []string{"rm", "delete"}, Short: "Stop running the app on one of its extra servers (asks first; --yes to skip)", Args: "<app> <server>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("yes", false, "Do not ask; go ahead")
					f.Bool("confirm", false, "Same as --yes")
				},
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					consoleID, name, err := appServerRef(cl, c.Arg(1))
					if err != nil {
						return err
					}
					d, err := cl.Get("/applications/"+pe(str(a, "uuid"))+"/destinations", nil)
					if err != nil {
						return err
					}
					var target any
					for _, dest := range list(d) {
						if str(dest, "server_uuid") == consoleID {
							target = dest
						}
					}
					if target == nil {
						return &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s does not run on %s.", str(a, "name"), name)}
					}
					if boolean(target, "is_primary") {
						return &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %s is the first server of %s (where it was created) and cannot be removed.", name, str(a, "name"))}
					}
					if err := askYes(c, fmt.Sprintf("stop running %s on %s (visitors move to the other copies; the server and its data stay)", str(a, "name"), name)); err != nil {
						return err
					}
					r, err := cl.Do(Req{Method: "DELETE", Path: "/applications/" + pe(str(a, "uuid")) + "/destinations/" + pe(str(target, "uuid"))})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Println(firstNonEmpty(str(r.Data, "message"), "Copy removed."))
					return nil
				},
			},
		},
	}
}

// appServerRef resolves one of the team's app servers (by name, hostname or uuid) to the id the apps API uses for it.
func appServerRef(cl *Client, ref string) (consoleID, name string, err error) {
	s, err := resolvePurchased(cl, ref)
	if err != nil {
		return "", "", err
	}
	name = firstNonEmpty(str(s, "name"), ref)
	if str(s, "kind") != "app" || str(s, "server_uuid") == "" {
		return "", "", &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %s is not an app server (a VPS or database server cannot run an app copy).", name)}
	}
	return str(s, "server_uuid"), name, nil
}

// serversByConsoleID maps the id the apps API uses for a server to its purchased-server record (name, city); empty on failure.
func serversByConsoleID(cl *Client) map[string]any {
	out := map[string]any{}
	if all, err := getAllPages(cl, "/hostwolf/servers", nil); err == nil {
		for _, s := range all {
			if id := str(s, "server_uuid"); id != "" {
				out[id] = s
			}
		}
	}
	return out
}
