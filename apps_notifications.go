package main

import "strings"

var emailEvents = []string{"deployment-success", "deployment-failure", "status-change", "restart-limit-reached", "backup-success", "backup-failure", "scheduled-task-success", "scheduled-task-failure", "server-disk-usage", "server-reachable", "server-unreachable", "server-patch", "autoscaling-region-fallback"}

// Only what a customer decides: which events send an email. The mail transport switches and the housekeeping events of the platform
// (container cleanup, proxy version) are Hostwolf's job and stay out of the command.
var emailSwitches = map[string]string{}

func appsNotificationsCmd() *Command {
	return &Command{Name: "notifications", Short: "Team notification preferences", Sub: []*Command{{Name: "email", Short: "Team email notification preferences", Default: "get", Sub: []*Command{
		{Name: "get", Short: "Show email notification preferences", Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Get("/notifications/email", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			for flag, key := range emailSwitches {
				if v, ok := field(d, key).(bool); ok {
					value := "off"
					if v {
						value = "on"
					}
					kv(c, flag, value)
				}
			}
			for _, event := range emailEvents {
				key := strings.ReplaceAll(event, "-", "_") + "_email_notifications"
				if v, ok := field(d, key).(bool); ok {
					value := "off"
					if v {
						value = "on"
					}
					kv(c, event, value)
				}
			}
			return nil
		}},
		{Name: "set", Short: "Change email event preferences", Flags: func(f *flagSet) {
			for flag := range emailSwitches {
				f.Bool(flag, false, "Set "+flag+" (true or false)")
			}
			for _, event := range emailEvents {
				f.Bool(event, false, "Send email for "+strings.ReplaceAll(event, "-", " ")+" (true or false)")
			}
		}, Run: func(c *Ctx) error {
			body := map[string]any{}
			for flag, key := range emailSwitches {
				if c.IsSet(flag) {
					body[key] = c.Bool(flag)
				}
			}
			for _, event := range emailEvents {
				if c.IsSet(event) {
					body[strings.ReplaceAll(event, "-", "_")+"_email_notifications"] = c.Bool(event)
				}
			}
			if len(body) == 0 {
				return usagef("pass an email event flag to change")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			d, err := cl.Send("PATCH", "/notifications/email", body)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, d)
			}
			c.Println("Email notification preferences saved.")
			return nil
		}},
	}}}}
}
