package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// parseMemoryMB reads 512, 512m, 2g or 1.5g as megabytes (64 to 1048576).
func parseMemoryMB(v string) (int, error) {
	v = strings.ToLower(v)
	mult := 1.0
	switch {
	case strings.HasSuffix(v, "gb") || strings.HasSuffix(v, "g"):
		mult = 1024
		v = strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(v, "b"), "g"), " ")
	case strings.HasSuffix(v, "mb") || strings.HasSuffix(v, "m"):
		v = strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(v, "b"), "m"), " ")
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("use a size such as 512m or 2g")
	}
	mb := int(n * mult)
	if mb < 64 || mb > 1048576 {
		return 0, fmt.Errorf("must be between 64 MB and 1048576 MB")
	}
	return mb, nil
}

func appsRunCmd() *Command {
	return &Command{Name: "run", Short: "Run a command once in a fresh app container", Args: "<app> -- <cmd> [args…]", MinArgs: 2, MaxArgs: -1,
		Long: `Uses the app's deployed image, variables, network and volumes, even when the app cannot start.
No web traffic. Default timeout 900 seconds, maximum 3600. Returns the command's exit code (124 means timeout).
Pass one quoted command for shell syntax. With --exec, arguments after -- are an argv array (required for images without a shell).
--follow prints a live buffer by polling. Without --follow, output is printed when the command finishes.`,
		Flags: func(f *flag.FlagSet) {
			f.Int("timeout", 900, "Command timeout in seconds (1–3600)")
			f.Bool("follow", false, "Poll and print live output")
			f.Bool("exec", false, "Run argv directly without a shell")
			f.String("memory", "", "Memory limit, such as 2g or 1536m (default 1g; at most the server's memory less 256 MB)")
			f.String("cpus", "", "CPU limit, such as 2 or 0.5 (default 1; at most the server's CPUs)")
		},
		Run: func(c *Ctx) error {
			timeout := c.Int("timeout")
			if timeout < 1 || timeout > 3600 {
				return usagef("--timeout must be between 1 and 3600 seconds")
			}
			body := map[string]any{"timeout": timeout}
			if v := strings.TrimSpace(c.String("memory")); v != "" {
				mb, err := parseMemoryMB(v)
				if err != nil {
					return usagef("--memory: %v", err)
				}
				body["memory"] = mb
			}
			if v := strings.TrimSpace(c.String("cpus")); v != "" {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil || n < 0.1 || n > 256 {
					return usagef("--cpus must be a number between 0.1 and 256")
				}
				body["cpus"] = n
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			app, err := resolveApp(cl, c.Arg(0))
			if err != nil {
				return err
			}
			var command any = c.Arg(1)
			if len(c.Args) > 2 {
				quoted := make([]string, len(c.Args)-1)
				for i, arg := range c.Args[1:] {
					quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
				}
				command = strings.Join(quoted, " ")
			}
			if c.Bool("exec") {
				command = c.Args[1:]
			}
			body["command"] = command
			path := "/applications/" + pe(str(app, "uuid")) + "/runs"
			r, err := cl.Do(Req{Method: "POST", Path: path, Body: body})
			if err != nil {
				return err
			}
			id := str(r.Data, "uuid")
			if id == "" {
				return fmt.Errorf("API returned no run UUID")
			}
			deadline := time.Now().Add(time.Duration(timeout+120) * time.Second)
			previous := ""
			for {
				run, err := cl.Get(path+"/"+pe(id), nil)
				if err != nil {
					return err
				}
				output := str(run, "output")
				if c.Bool("follow") && !c.JSON {
					if strings.HasPrefix(output, previous) {
						c.Printf("%s", output[len(previous):])
					} else {
						c.Printf("\n%s", output)
					}
					previous = output
				}
				status := str(run, "status")
				if status != "queued" && status != "running" {
					if c.JSON {
						if err := printJSON(c, run); err != nil {
							return err
						}
					} else if !c.Bool("follow") {
						c.Printf("%s", output)
					}
					if !c.JSON {
						if boolean(run, "truncated") {
							c.Printf("\nOutput was cut at 5 MB: only the first part is shown.")
						}
						c.Printf("\nRun %s: %s (exit %s)\n", id, status, str(run, "exit_code"))
					}
					code, ok := num(run, "exit_code")
					if !ok {
						return &ExitError{Code: 1, Msg: "The command could not be completed."}
					}
					if code != 0 {
						return &ExitError{Code: int(code), Msg: fmt.Sprintf("Command exited with code %d.", int(code))}
					}
					return nil
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("run %s has not finished; poll GET %s/%s", id, path, id)
				}
				sleepFn(2 * time.Second)
			}
		},
	}
}
