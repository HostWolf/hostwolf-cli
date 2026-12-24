// Command hostwolf is the command-line tool for Hostwolf Apps
// (console.hostwolf.net) and Hostwolf game servers (panel.hostwolf.net).
package main

import (
	"os"
)

// version is set at release time with -ldflags "-X main.version=x.y.z".
var version = "0.2.0"

func rootCmd() *Command {
	return &Command{
		Name:  "hostwolf",
		Short: "Hostwolf command-line tool: Hostwolf Apps and Hostwolf game servers from your terminal.",
		Long: `Sign in once with 'hostwolf login', then use 'hostwolf apps …' for app servers,
apps, databases and volumes, and 'hostwolf games …' for game servers.

'hostwolf apps vps create' orders a VPS (from account credit, or with a payment page).
'hostwolf apps servers create' prints a checkout link for any other new server.
Changes that raise a bill or delete data show what they would do and need --confirm.

Docs: https://app.hostwolf.net/developers/cli and https://game.hostwolf.net/developers/cli`,
		Sub: []*Command{
			loginCmd(), logoutCmd(), whoamiCmd(),
			appsCmd(), gamesCmd(), accountCmd(),
			versionCmd(), updateCmd(),
		},
	}
}

func main() {
	os.Exit(Execute(rootCmd(), os.Args[1:], defaultEnv()))
}
