package main

import "fmt"

func serverControlResolve(cl *Client, ref string, vps bool) (any, error) {
	if vps {
		return resolveVPS(cl, ref)
	}
	return resolvePurchased(cl, ref)
}

func appsServerProtectCmd(vps bool) *Command {
	return &Command{Name: "protect", Short: "Set server delete protection", Args: "<server>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) { f.Bool("off", false, "Turn protection off") },
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			s, err := serverControlResolve(cl, c.Arg(0), vps)
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "PUT", Path: "/hostwolf/servers/" + pe(str(s, "uuid")) + "/protection", Body: map[string]any{"protected": !c.Bool("off")}, Idempotent: true})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Protection on %s is %s.\n", serverDisplayName(s), map[bool]string{true: "on", false: "off"}[!c.Bool("off")])
			return nil
		},
	}
}

func appsServerLabelsCmd(vps bool) *Command {
	action := func(remove bool) *Command {
		name := "set"
		if remove {
			name = "remove"
		}
		return &Command{Name: name, Short: name + " server labels", Args: "<server> <key=value...>", MinArgs: 2, MaxArgs: -1,
			Run: func(c *Ctx) error {
				cl, err := c.apps()
				if err != nil {
					return err
				}
				s, err := serverControlResolve(cl, c.Arg(0), vps)
				if err != nil {
					return err
				}
				labels := map[string]string{}
				if current, ok := field(s, "labels").(map[string]any); ok {
					for k, v := range current {
						labels[k] = fmt.Sprint(v)
					}
				}
				if remove {
					for _, k := range c.Args[1:] {
						if !labelKeyRe.MatchString(k) {
							return usagef("invalid label key %q", k)
						}
						delete(labels, k)
					}
				} else {
					additions, err := parseLabels(c.Args[1:])
					if err != nil {
						return err
					}
					for k, v := range additions {
						labels[k] = v
					}
				}
				if len(labels) > 20 {
					return usagef("at most 20 labels")
				}
				r, err := cl.Do(Req{Method: "PATCH", Path: "/hostwolf/servers/" + pe(str(s, "uuid")) + "/labels", Body: map[string]any{"labels": labels}, Idempotent: true})
				if err != nil {
					return err
				}
				if c.JSON {
					return printJSON(c, r.Data)
				}
				c.Printf("Labels on %s updated.\n", serverDisplayName(s))
				return nil
			},
		}
	}
	return &Command{Name: "labels", Short: "Edit server labels", Sub: []*Command{action(false), action(true)}}
}
