package main

import (
	"errors"
	"fmt"
	"strings"
)

func appsServerPowerCmd(action string) *Command {
	return &Command{Name: action, Short: action + " an app server (--confirm to go ahead)", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			confirmFlag(f, "Confirm the server power operation")
			f.String("idempotency-key", "", "Reuse this key on retries")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			s, err := resolvePurchased(cl, c.Args[0])
			if err != nil {
				return err
			}
			if str(s, "kind") != "app" {
				return fmt.Errorf("this is not an app server")
			}
			if boolean(s, "autoscaled") && action != "restart" {
				return fmt.Errorf("this server was added by autoscaling and is managed automatically: it can only be restarted, not stopped or started by hand")
			}
			if !c.Bool("confirm") {
				message := "Apps without a copy on another server will be offline for about a minute."
				if action == "stop" {
					message = "Its apps and included databases go offline. A stopped server still costs the same."
				}
				if action == "start" {
					message = "The server, its apps and included databases will start."
				}
				if c.JSON {
					if err := printJSON(c, map[string]any{"confirm_required": true, "action": action, "message": message}); err != nil {
						return err
					}
				} else {
					c.Printf("%s\n", message)
				}
				return &ExitError{Code: exitConfirm, Msg: "Not done. Run the same command with --confirm."}
			}
			key := firstNonEmpty(c.String("idempotency-key"), newUUID())
			res, err := cl.Do(Req{Method: "POST", Path: "/servers/" + pe(str(s, "uuid")) + "/" + action, Body: map[string]any{"confirm": true}, Headers: map[string]string{"Idempotency-Key": key}, Idempotent: true})
			if err != nil {
				// A copy added by autoscaling may be restarted once per 10 minutes: the API says when to try again.
				var ae *APIError
				if boolean(s, "autoscaled") && errors.As(err, &ae) && ae.Status == 409 {
					return &ExitError{Code: exitError, Msg: "Not done, nothing was changed: " + strings.TrimSpace(ae.Message)}
				}
				return err
			}
			if c.JSON {
				return printJSON(c, res.Data)
			}
			c.Printf("Server %s queued. Request key: %s\n", action, key)
			return nil
		}}
}
