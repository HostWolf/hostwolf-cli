package main

// ---- VPS hard reset --------------------------------------------------------------------

func appsVPSResetCmd() *Command {
	return &Command{
		Name: "reset", Aliases: []string{"hard-reset"}, Short: "Hard reset a VPS that no longer answers to reboot (asks first; --yes to skip)", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Long: `A hard reset force power-cycles the VPS like pulling the plug, for a VPS that
no longer answers to 'hostwolf apps vps reboot'. Everything in its RAM is lost
and files being written may be damaged, so try a reboot first. The VPS is busy
until it is ready again and then sends server.ready with reason reset.

Without --yes the command asks on a terminal; without a terminal (or with
--json) it only says what it would do and exits with code 3.`,
		Examples: []string{"hostwolf apps vps reset my-vps", "hostwolf apps vps reset my-vps --yes"},
		Flags: func(f *flagSet) {
			f.Bool("yes", false, "Do not ask; go ahead")
			f.Bool("confirm", false, "Same as --yes")
		},
		Run: func(c *Ctx) error {
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			what := "hard reset VPS " + vpsLabel(v) + " (a forced power cycle like pulling the plug): everything in its RAM is lost and files being written may be damaged. Try reboot first if the VPS still answers"
			if err := askYes(c, what); err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/hostwolf/vps/" + pe(str(v, "uuid")) + "/actions", Body: map[string]any{"action": "reset", "confirm": true}})
			if err != nil {
				return vpsError(orderError(err), v)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("Hard reset of %s has started. The VPS is busy until it is ready.\n", vpsLabel(v))
			c.Printf("Follow it with: hostwolf apps vps get %s\n", str(v, "uuid"))
			return nil
		},
	}
}
