package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---- workers and the release command ----------------------------------------------------

func appsWorkersCmd() *Command {
	return &Command{
		Name: "workers", Aliases: []string{"worker"}, Short: "Background workers of an app and its release command", Default: "list",
		Long: `A worker runs your app's code and variables with its own command and no web
address (queue consumers, bots, background loops). It is rebuilt after each
successful deploy of the web app; a new or changed worker runs after its next
deploy. Workers cost nothing extra: they run on your app servers.

The release command runs once on every deploy, in a new container with the new
code, before the new version starts (for example database migrations). If it
fails, the deploy stops and the current version keeps running.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List an app's workers, its release command and start command", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					d, err := cl.Get(workersPath(a), nil)
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, d)
					}
					var rows [][]string
					for _, w := range list(d) {
						rows = append(rows, []string{workerName(w), str(w, "command"), str(w, "replicas"), firstNonEmpty(str(w, "server_name"), str(w, "server_uuid"), "-"),
							firstNonEmpty(str(w, "city"), "-"), firstNonEmpty(str(w, "status"), "-"), lastDeploy(w)})
					}
					if len(rows) == 0 {
						c.Printf("%s has no workers. Add one: hostwolf apps workers create %s --name worker --command \"…\"\n", str(a, "name"), str(a, "name"))
					} else {
						table(c, []string{"NAME", "COMMAND", "COPIES", "SERVER", "CITY", "STATUS", "LAST DEPLOY"}, rows)
					}
					c.Println()
					kv(c, "Release command", firstNonEmpty(str(d, "release_command"), "none"),
						"Start command (web)", firstNonEmpty(str(d, "start_command"), "default (detected by the build, or the image's own command)"))
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one worker", Args: "<app> <worker>", MinArgs: 2, MaxArgs: 2,
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					w, err := resolveWorker(cl, a, c.Arg(1))
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, w)
					}
					printWorker(c, w)
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"add", "new"}, Short: "Add a worker to an app (deploy it afterwards, or pass --deploy)", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Long: `Adds a worker with the app's repository, build settings and variables and its
own command. It runs on the app's server unless --server names another of
your app servers (they reach each other over your private network). At most
10 workers per app. For Dockerfile and image apps the command replaces the
image's CMD; use sh -c '...' for shell features.`,
				Examples: []string{"hostwolf apps workers create my-app --name worker --command \"php artisan queue:work\" --deploy",
					"hostwolf apps workers create my-app --name mailer --command \"node mailer.js\" --server other-server --copies 2"},
				Flags: func(f *flagSet) {
					f.String("name", "", "Short name: lowercase letters, numbers and dashes, starting with a letter (not web or release)")
					f.String("command", "", "Command the worker runs")
					f.String("server", "", "App server (uuid, name or hostname; default: the app's server)")
					f.Int("copies", 0, "Copies of the worker on its server, 1-10 (default 1)")
					f.Bool("deploy", false, "Deploy the worker right after adding it")
				},
				Run: func(c *Ctx) error {
					name, command := strings.TrimSpace(c.String("name")), strings.TrimSpace(c.String("command"))
					if name == "" || command == "" {
						return usagef("--name and --command are required")
					}
					if c.IsSet("copies") && (c.Int("copies") < 1 || c.Int("copies") > 10) {
						return usagef("--copies must be 1-10")
					}
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					body := map[string]any{"name": name, "command": command}
					if s := c.String("server"); s != "" {
						srv, err := resolvePurchased(cl, s)
						if err != nil {
							return err
						}
						body["server_uuid"] = str(srv, "uuid")
					}
					if c.IsSet("copies") {
						body["replicas"] = c.Int("copies")
					}
					r, err := cl.Do(Req{Method: "POST", Path: workersPath(a), Body: body})
					if err != nil {
						return err
					}
					if c.JSON && !c.Bool("deploy") {
						return printJSON(c, r.Data)
					}
					if !c.JSON {
						c.Printf("Worker %s added to %s on %s. It is not running yet.\n", workerName(r.Data), str(a, "name"), firstNonEmpty(str(r.Data, "server_name"), "the app's server"))
					}
					if c.Bool("deploy") {
						return deployWorker(c, cl, a, r.Data, false, false, "")
					}
					c.Printf("Deploy it with: hostwolf apps workers deploy %s %s\n", str(a, "name"), workerName(r.Data))
					return nil
				},
			},
			{
				Name: "update", Aliases: []string{"set", "edit"}, Short: "Change a worker's command, copies or name (applies on its next deploy)", Args: "<app> <worker>", MinArgs: 2, MaxArgs: 2,
				Examples: []string{"hostwolf apps workers update my-app worker --copies 3 --deploy", "hostwolf apps workers update my-app worker --command \"php artisan queue:work --tries=3\""},
				Flags: func(f *flagSet) {
					f.String("command", "", "New command")
					f.Int("copies", 0, "Copies, 1-10")
					f.String("name", "", "New short name")
					f.Bool("deploy", false, "Deploy the worker right after saving so the change applies now")
				},
				Run: func(c *Ctx) error {
					body := map[string]any{}
					if c.IsSet("command") {
						if strings.TrimSpace(c.String("command")) == "" {
							return usagef("--command cannot be empty")
						}
						body["command"] = c.String("command")
					}
					if c.IsSet("copies") {
						if c.Int("copies") < 1 || c.Int("copies") > 10 {
							return usagef("--copies must be 1-10")
						}
						body["replicas"] = c.Int("copies")
					}
					if c.IsSet("name") {
						body["name"] = strings.TrimSpace(c.String("name"))
					}
					if len(body) == 0 && !c.Bool("deploy") {
						return usagef("pass --command, --copies or --name")
					}
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					w, err := resolveWorker(cl, a, c.Arg(1))
					if err != nil {
						return err
					}
					if len(body) > 0 {
						r, err := cl.Do(Req{Method: "PATCH", Path: workersPath(a) + "/" + pe(str(w, "uuid")), Body: body, Idempotent: true})
						if err != nil {
							return err
						}
						w = r.Data
						if c.JSON && !c.Bool("deploy") {
							return printJSON(c, w)
						}
						if !c.JSON {
							if c.Bool("deploy") {
								c.Printf("Saved worker %s.\n", workerName(w))
							} else {
								c.Printf("Saved worker %s. The change applies on its next deploy: hostwolf apps workers deploy %s %s\n", workerName(w), str(a, "name"), workerName(w))
							}
						}
					}
					if c.Bool("deploy") {
						return deployWorker(c, cl, a, w, false, false, "")
					}
					return nil
				},
			},
			{
				Name: "deploy", Short: "Deploy only this worker (the web app is not deployed)", Args: "<app> <worker>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					f.Bool("follow", false, "Stream the build log until the deployment finishes (exit 1 if it fails)")
					f.Bool("wait", false, "Wait until the deployment finishes, without the log")
					f.String("timeout", "30m", "Longest wait with --follow/--wait")
				},
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					w, err := resolveWorker(cl, a, c.Arg(1))
					if err != nil {
						return err
					}
					return deployWorker(c, cl, a, w, c.Bool("follow"), c.Bool("wait"), c.String("timeout"))
				},
			},
			{
				Name: "delete", Aliases: []string{"rm", "remove"}, Short: "Stop and delete a worker and its scheduled jobs; needs --confirm", Args: "<app> <worker>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) { confirmFlag(f, "Delete the worker and its scheduled jobs") },
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					w, err := resolveWorker(cl, a, c.Arg(1))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						msg := "Not done. Run the same command with --confirm to delete the worker."
						if c.JSON {
							if err := printJSON(c, map[string]any{"deleted": false, "confirm_required": true, "worker": w}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						c.Printf("This would stop and delete worker %s of %s (%s) and its scheduled jobs.\n", workerName(w), str(a, "name"), str(w, "command"))
						c.Printf("The web app and its other workers keep running.\n")
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					r, err := cl.Do(Req{Method: "DELETE", Path: workersPath(a) + "/" + pe(str(w, "uuid")), Body: map[string]any{"confirm": true}, Idempotent: true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Worker %s of %s is being deleted.\n", workerName(w), str(a, "name"))
					return nil
				},
			},
			{
				Name: "release", Aliases: []string{"release-command"}, Short: "Show, set or clear the release command that runs once per deploy", Args: "<app> [command]", MinArgs: 1, MaxArgs: 2,
				Long: `The release command runs once on every deploy in a new container with the new
code and the app's variables, after the build and before the new version
starts. If it fails, the deploy stops and the current version keeps running.
Without a command (and without --clear) the current one is shown.`,
				Examples: []string{"hostwolf apps workers release my-app \"php artisan migrate --force\"", "hostwolf apps workers release my-app --clear"},
				Flags:    func(f *flagSet) { f.Bool("clear", false, "Remove the release command") },
				Run: func(c *Ctx) error {
					cmd := strings.TrimSpace(c.Arg(1))
					if cmd != "" && c.Bool("clear") {
						return usagef("pass a command or --clear, not both")
					}
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					if cmd == "" && !c.Bool("clear") {
						d, err := cl.Get(workersPath(a), nil)
						if err != nil {
							return err
						}
						if c.JSON {
							return printJSON(c, map[string]any{"release_command": field(d, "release_command")})
						}
						c.Printf("Release command of %s: %s\n", str(a, "name"), firstNonEmpty(str(d, "release_command"), "none"))
						return nil
					}
					var value any
					if cmd != "" {
						value = cmd
					}
					r, err := cl.Do(Req{Method: "PUT", Path: "/applications/" + pe(str(a, "uuid")) + "/release-command", Body: map[string]any{"command": value}, Idempotent: true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					if rc := str(r.Data, "release_command"); rc != "" {
						c.Printf("Release command of %s: %s\nIt runs once on the next deploy, before the new version starts.\n", str(a, "name"), rc)
					} else {
						c.Printf("%s has no release command now.\n", str(a, "name"))
					}
					return nil
				},
			},
		},
	}
}

// appsWeb resolves the <app> argument (the web app).
func appsWeb(c *Ctx) (*Client, any, error) {
	cl, err := c.apps()
	if err != nil {
		return nil, nil, err
	}
	a, err := resolveApp(cl, c.Arg(0))
	if err != nil {
		return nil, nil, err
	}
	return cl, a, nil
}

func workersPath(a any) string { return "/applications/" + pe(str(a, "uuid")) + "/workers" }

// workerName is the worker's short name ("worker"), not the long app name ("shop · worker").
func workerName(w any) string {
	return firstNonEmpty(str(w, "process"), str(w, "name"), str(w, "uuid"))
}

func lastDeploy(w any) string {
	if field(w, "last_deployment") == nil {
		return "never"
	}
	return strings.TrimSpace(str(w, "last_deployment.status") + " " + str(w, "last_deployment.finished_at"))
}

func printWorker(c *Ctx, w any) {
	kv(c, "Worker", workerName(w), "UUID", str(w, "uuid"), "Command", str(w, "command"), "Copies", str(w, "replicas"),
		"Server", firstNonEmpty(str(w, "server_name"), str(w, "server_uuid")), "City", str(w, "city"), "Status", str(w, "status"),
		"Last deploy", lastDeploy(w), "Created", str(w, "created_at"))
}

func resolveWorker(cl *Client, a any, ref string) (any, error) {
	d, err := cl.Get(workersPath(a), nil)
	if err != nil {
		return nil, err
	}
	w, err := pick(list(d), ref, "worker", "process", "name")
	var ee *ExitError
	if errors.As(err, &ee) && ee.Code == exitNotFound {
		ee.Msg = fmt.Sprintf("Error: %s has no worker %q. See 'hostwolf apps workers list %s'.", str(a, "name"), ref, str(a, "name"))
	}
	return w, err
}

func deployWorker(c *Ctx, cl *Client, a, w any, follow, wait bool, timeout string) error {
	r, err := cl.Do(Req{Method: "POST", Path: workersPath(a) + "/" + pe(str(w, "uuid")) + "/deploy"})
	if err != nil {
		return err
	}
	dep := str(r.Data, "deployment_uuid")
	if c.JSON && !follow && !wait {
		return printJSON(c, r.Data)
	}
	if dep == "" {
		c.Info("%s", firstNonEmpty(str(r.Data, "message"), "Deployment queued."))
		return nil
	}
	if !c.JSON {
		c.Info("Deployment %s queued for worker %s of %s.", dep, workerName(w), str(a, "name"))
	}
	if !follow && !wait {
		c.Info("Follow it with: hostwolf apps deployments %s --follow %s", str(w, "uuid"), dep)
		return nil
	}
	return followDeployment(c, cl, dep, follow, firstNonEmpty(timeout, "30m"))
}

// ---- scheduled jobs ------------------------------------------------------------------------

func appsJobsCmd() *Command {
	workerFlag := func(f *flagSet) {
		f.String("worker", "", "The job runs in this worker (name or uuid) instead of the web app")
	}
	return &Command{
		Name: "jobs", Aliases: []string{"job", "cron"}, Short: "Scheduled jobs (cron) of an app and its workers", Default: "list",
		Long: `A scheduled job runs a command inside the app's running container (or one of
its workers' with --worker) at the times of its schedule: a cron expression
with 5 fields ("*/15 * * * *") or hourly, daily, weekly, monthly, yearly. The
schedule is read in the job's timezone (default UTC). A job is skipped while
its app or worker is not running. Jobs are named by name or uuid; a name that
is used in the web app and a worker needs --worker.`,
		Sub: []*Command{
			{
				Name: "list", Aliases: []string{"ls"}, Short: "List the jobs of an app and its workers with their last run", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					jobs, err := allJobs(cl, a, "")
					if err != nil {
						return err
					}
					if c.JSON {
						out := []any{}
						for _, j := range jobs {
							m := map[string]any{"runs_in": j.scope.label, "app_uuid": j.scope.uuid}
							if t, ok := j.task.(map[string]any); ok {
								for k, v := range t {
									m[k] = v
								}
							}
							out = append(out, m)
						}
						return printJSON(c, out)
					}
					if len(jobs) == 0 {
						c.Printf("%s has no scheduled jobs. Add one: hostwolf apps jobs create %s --name cleanup --schedule \"0 3 * * *\" --command \"…\"\n", str(a, "name"), str(a, "name"))
						return nil
					}
					var rows [][]string
					for _, j := range jobs {
						last := "never"
						if ex, err := cl.Get(jobPath(j)+"/executions", nil); err == nil {
							if l := list(ex); len(l) > 0 {
								last = strings.TrimSpace(str(l[0], "status") + " " + firstNonEmpty(str(l[0], "started_at"), str(l[0], "created_at")))
							}
						} else {
							last = "-"
						}
						rows = append(rows, []string{str(j.task, "name"), str(j.task, "frequency"), firstNonEmpty(str(j.task, "timezone"), "UTC"), j.scope.label, onOff(boolean(j.task, "enabled")), last})
					}
					table(c, []string{"NAME", "SCHEDULE", "TIMEZONE", "RUNS IN", "ENABLED", "LAST RUN"}, rows)
					return nil
				},
			},
			{
				Name: "get", Aliases: []string{"show"}, Short: "Show one job", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2, Flags: workerFlag,
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					j, err := resolveJob(cl, a, c.Arg(1), c.String("worker"))
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, j.task)
					}
					printJob(c, j)
					return nil
				},
			},
			{
				Name: "create", Aliases: []string{"add", "new"}, Short: "Add a scheduled job to an app or one of its workers", Args: "<app>", MinArgs: 1, MaxArgs: 1,
				Examples: []string{"hostwolf apps jobs create my-app --name cleanup --schedule \"0 3 * * *\" --command \"php artisan cleanup\" --timezone Europe/Berlin",
					"hostwolf apps jobs create my-app --name report --schedule hourly --command \"node report.js\" --worker worker"},
				Flags: func(f *flagSet) {
					f.String("name", "", "Job name")
					f.String("schedule", "", "Cron expression with 5 fields (\"*/5 * * * *\") or hourly, daily, weekly, monthly, yearly")
					f.String("command", "", "Command to run (at most 2000 characters)")
					workerFlag(f)
					f.String("timezone", "", "IANA timezone the schedule is read in, e.g. Europe/Berlin (default UTC)")
					f.Int("timeout", 0, "Stop the run after this many seconds (default 300, at most 36000)")
					f.Bool("disabled", false, "Add it switched off")
				},
				Run: func(c *Ctx) error {
					name, sched, command := strings.TrimSpace(c.String("name")), strings.TrimSpace(c.String("schedule")), strings.TrimSpace(c.String("command"))
					if name == "" || sched == "" || command == "" {
						return usagef("--name, --schedule and --command are required")
					}
					if c.IsSet("timeout") && (c.Int("timeout") < 1 || c.Int("timeout") > 36000) {
						return usagef("--timeout must be 1-36000 seconds")
					}
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					scope, err := jobScope(cl, a, c.String("worker"))
					if err != nil {
						return err
					}
					body := map[string]any{"name": name, "frequency": sched, "command": command}
					if tz := strings.TrimSpace(c.String("timezone")); tz != "" {
						body["timezone"] = tz
					}
					if c.IsSet("timeout") {
						body["timeout"] = c.Int("timeout")
					}
					if c.Bool("disabled") {
						body["enabled"] = false
					}
					r, err := cl.Do(Req{Method: "POST", Path: "/applications/" + pe(scope.uuid) + "/scheduled-tasks", Body: body})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					state := "on"
					if c.Bool("disabled") {
						state = "off"
					}
					c.Printf("Job %s added to %s (runs in %s): %s, %s, %s.\n", str(r.Data, "name"), str(a, "name"), scope.label, str(r.Data, "frequency"), firstNonEmpty(str(r.Data, "timezone"), "UTC"), state)
					c.Printf("Run it now with: hostwolf apps jobs run %s %s --wait\n", str(a, "name"), str(r.Data, "name"))
					return nil
				},
			},
			{
				Name: "update", Aliases: []string{"set", "edit"}, Short: "Change a job's schedule, command, timezone, timeout or name", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					workerFlag(f)
					f.String("name", "", "New name")
					f.String("schedule", "", "New schedule")
					f.String("command", "", "New command")
					f.String("timezone", "", "New timezone ('UTC' or '' for UTC)")
					f.Int("timeout", 0, "New timeout in seconds")
				},
				Run: func(c *Ctx) error {
					body := map[string]any{}
					for flag, key := range map[string]string{"name": "name", "schedule": "frequency", "command": "command"} {
						if c.IsSet(flag) {
							if strings.TrimSpace(c.String(flag)) == "" {
								return usagef("--%s cannot be empty", flag)
							}
							body[key] = strings.TrimSpace(c.String(flag))
						}
					}
					if c.IsSet("timezone") {
						if tz := strings.TrimSpace(c.String("timezone")); tz == "" || strings.EqualFold(tz, "UTC") {
							body["timezone"] = nil
						} else {
							body["timezone"] = tz
						}
					}
					if c.IsSet("timeout") {
						body["timeout"] = c.Int("timeout")
					}
					if len(body) == 0 {
						return usagef("pass at least one of --name, --schedule, --command, --timezone, --timeout")
					}
					return updateJob(c, body, "Saved job %s.")
				},
			},
			{
				Name: "enable", Aliases: []string{"on"}, Short: "Switch a job on", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2, Flags: workerFlag,
				Run: func(c *Ctx) error { return updateJob(c, map[string]any{"enabled": true}, "Job %s is on.") },
			},
			{
				Name: "disable", Aliases: []string{"off"}, Short: "Switch a job off (it stays, without running)", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2, Flags: workerFlag,
				Run: func(c *Ctx) error { return updateJob(c, map[string]any{"enabled": false}, "Job %s is off.") },
			},
			{
				Name: "run", Aliases: []string{"exec", "now"}, Short: "Run a job now; --wait prints its output (exit 1 if it fails)", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2,
				Examples: []string{"hostwolf apps jobs run my-app cleanup --wait"},
				Flags: func(f *flagSet) {
					workerFlag(f)
					f.Bool("wait", false, "Wait until the run finishes, print its output and exit 1 if it failed")
					f.String("timeout", "30m", "Longest wait with --wait")
				},
				Run: func(c *Ctx) error {
					limit, err := time.ParseDuration(c.String("timeout"))
					if err != nil || limit <= 0 {
						return usagef("--timeout must be a duration like 30m")
					}
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					j, err := resolveJob(cl, a, c.Arg(1), c.String("worker"))
					if err != nil {
						return err
					}
					r, err := cl.Do(Req{Method: "POST", Path: jobPath(j) + "/execute"})
					if err != nil {
						return err
					}
					exec := str(r.Data, "execution_uuid")
					if !c.Bool("wait") {
						if c.JSON {
							return printJSON(c, r.Data)
						}
						c.Printf("Job %s started (run %s).\n", str(j.task, "name"), firstNonEmpty(exec, "queued"))
						c.Printf("See its output with: hostwolf apps jobs logs %s %s%s\n", str(a, "name"), str(j.task, "name"), workerArg(j))
						return nil
					}
					if exec == "" {
						return &ExitError{Code: exitError, Msg: "Error: the API did not return the run's id, so it cannot be followed. See 'hostwolf apps jobs logs'."}
					}
					if !c.JSON {
						c.Info("Job %s started (run %s); waiting for it to finish…", str(j.task, "name"), exec)
					}
					return waitJobRun(c, cl, j, exec, limit)
				},
			},
			{
				Name: "logs", Aliases: []string{"runs", "executions"}, Short: "The newest runs of a job with status, time, duration and output", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					workerFlag(f)
					f.Int("limit", 5, "How many runs")
				},
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					j, err := resolveJob(cl, a, c.Arg(1), c.String("worker"))
					if err != nil {
						return err
					}
					d, err := cl.Get(jobPath(j)+"/executions", nil)
					if err != nil {
						return err
					}
					runs := list(d)
					if n := c.Int("limit"); n > 0 && len(runs) > n {
						runs = runs[:n]
					}
					if c.JSON {
						return printJSON(c, runs)
					}
					if len(runs) == 0 {
						c.Printf("Job %s has not run yet. Run it now: hostwolf apps jobs run %s %s%s --wait\n", str(j.task, "name"), str(a, "name"), str(j.task, "name"), workerArg(j))
						return nil
					}
					for i, x := range runs {
						if i > 0 {
							c.Println()
						}
						printRun(c, x)
					}
					return nil
				},
			},
			{
				Name: "delete", Aliases: []string{"rm", "remove"}, Short: "Delete a scheduled job; needs --confirm", Args: "<app> <job>", MinArgs: 2, MaxArgs: 2,
				Flags: func(f *flagSet) {
					workerFlag(f)
					confirmFlag(f, "Delete the job")
				},
				Run: func(c *Ctx) error {
					cl, a, err := appsWeb(c)
					if err != nil {
						return err
					}
					j, err := resolveJob(cl, a, c.Arg(1), c.String("worker"))
					if err != nil {
						return err
					}
					if !c.Bool("confirm") {
						msg := "Not done. Run the same command with --confirm to delete the job."
						if c.JSON {
							if err := printJSON(c, map[string]any{"deleted": false, "confirm_required": true, "job": j.task, "runs_in": j.scope.label}); err != nil {
								return err
							}
							return &ExitError{Code: exitConfirm, Msg: msg}
						}
						c.Printf("This would delete job %s of %s (runs in %s, %s: %s).\n", str(j.task, "name"), str(a, "name"), j.scope.label, str(j.task, "frequency"), str(j.task, "command"))
						return &ExitError{Code: exitConfirm, Msg: msg}
					}
					r, err := cl.Do(Req{Method: "DELETE", Path: jobPath(j), Idempotent: true})
					if err != nil {
						return err
					}
					if c.JSON {
						return printJSON(c, r.Data)
					}
					c.Printf("Job %s deleted.\n", str(j.task, "name"))
					return nil
				},
			},
		},
	}
}

// jobOwner is where jobs live: the web app ("web") or one of its workers.
type jobOwner struct{ uuid, label string }

type job struct {
	scope jobOwner
	task  any
}

func jobPath(j job) string {
	return "/applications/" + pe(j.scope.uuid) + "/scheduled-tasks/" + pe(str(j.task, "uuid"))
}

func workerArg(j job) string {
	if j.scope.label == "web" {
		return ""
	}
	return " --worker " + j.scope.label
}

// jobScopes is the web app and its workers; only the web app when workers can't be listed.
func jobScopes(cl *Client, a any) ([]jobOwner, error) {
	scopes := []jobOwner{{uuid: str(a, "uuid"), label: "web"}}
	d, err := cl.Get(workersPath(a), nil)
	if err != nil {
		if isNotFound(err) {
			return scopes, nil
		}
		return nil, err
	}
	for _, w := range list(d) {
		scopes = append(scopes, jobOwner{uuid: str(w, "uuid"), label: workerName(w)})
	}
	return scopes, nil
}

// jobScope is the web app, or the worker named by --worker.
func jobScope(cl *Client, a any, worker string) (jobOwner, error) {
	if worker == "" {
		return jobOwner{uuid: str(a, "uuid"), label: "web"}, nil
	}
	w, err := resolveWorker(cl, a, worker)
	if err != nil {
		return jobOwner{}, err
	}
	return jobOwner{uuid: str(w, "uuid"), label: workerName(w)}, nil
}

func allJobs(cl *Client, a any, worker string) ([]job, error) {
	var scopes []jobOwner
	if worker != "" {
		s, err := jobScope(cl, a, worker)
		if err != nil {
			return nil, err
		}
		scopes = []jobOwner{s}
	} else {
		var err error
		if scopes, err = jobScopes(cl, a); err != nil {
			return nil, err
		}
	}
	var out []job
	for _, s := range scopes {
		d, err := cl.Get("/applications/"+pe(s.uuid)+"/scheduled-tasks", nil)
		if err != nil {
			return nil, err
		}
		for _, t := range list(d) {
			out = append(out, job{scope: s, task: t})
		}
	}
	return out, nil
}

func resolveJob(cl *Client, a any, ref, worker string) (job, error) {
	jobs, err := allJobs(cl, a, worker)
	if err != nil {
		return job{}, err
	}
	for _, j := range jobs {
		if str(j.task, "uuid") == ref {
			return j, nil
		}
	}
	var hits []job
	for _, j := range jobs {
		if strings.EqualFold(str(j.task, "name"), ref) {
			hits = append(hits, j)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return job{}, &ExitError{Code: exitNotFound, Msg: fmt.Sprintf("Error: %s has no scheduled job %q. See 'hostwolf apps jobs list %s'.", str(a, "name"), ref, str(a, "name"))}
	}
	var where []string
	for _, h := range hits {
		where = append(where, h.scope.label+" ("+str(h.task, "uuid")+")")
	}
	return job{}, &ExitError{Code: exitUsage, Msg: fmt.Sprintf("Error: %d jobs are called %q: %s. Pass --worker or the job's uuid.", len(hits), ref, strings.Join(where, ", "))}
}

func updateJob(c *Ctx, body map[string]any, done string) error {
	cl, a, err := appsWeb(c)
	if err != nil {
		return err
	}
	j, err := resolveJob(cl, a, c.Arg(1), c.String("worker"))
	if err != nil {
		return err
	}
	r, err := cl.Do(Req{Method: "PATCH", Path: jobPath(j), Body: body, Idempotent: true})
	if err != nil {
		return err
	}
	if c.JSON {
		return printJSON(c, r.Data)
	}
	c.Printf(done+"\n", firstNonEmpty(str(r.Data, "name"), str(j.task, "name")))
	return nil
}

func printJob(c *Ctx, j job) {
	kv(c, "Job", str(j.task, "name"), "UUID", str(j.task, "uuid"), "Runs in", j.scope.label, "Schedule", str(j.task, "frequency"),
		"Timezone", firstNonEmpty(str(j.task, "timezone"), "UTC"), "Command", str(j.task, "command"), "Timeout", secondsText(j.task, "timeout"),
		"Enabled", onOff(boolean(j.task, "enabled")), "Created", str(j.task, "created_at"))
}

func printRun(c *Ctx, x any) {
	kv(c, "Run", str(x, "uuid"), "Status", str(x, "status"), "Started", firstNonEmpty(str(x, "started_at"), str(x, "created_at")),
		"Finished", str(x, "finished_at"), "Duration", secondsText(x, "duration"))
	out := strings.TrimRight(str(x, "message"), "\n")
	if out == "" {
		c.Printf("  (no output)\n")
		return
	}
	for _, line := range strings.Split(out, "\n") {
		c.Printf("  %s\n", line)
	}
}

func secondsText(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%gs", float64(int(f*10))/10)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// waitJobRun polls a job's runs until the run exec has finished.
func waitJobRun(c *Ctx, cl *Client, j job, exec string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	step := 2 * time.Second
	for tries := int(limit/step) + 1; tries > 0; tries-- {
		d, err := cl.Get(jobPath(j)+"/executions", nil)
		if err != nil {
			return err
		}
		for _, x := range list(d) {
			if str(x, "uuid") != exec {
				continue
			}
			st := str(x, "status")
			if st == "running" || st == "" {
				break
			}
			if c.JSON {
				if err := printJSON(c, x); err != nil {
					return err
				}
			} else {
				printRun(c, x)
			}
			if st != "success" {
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: job %s %s.", str(j.task, "name"), st)}
			}
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		sleepFn(step)
	}
	return &ExitError{Code: exitError, Msg: fmt.Sprintf("Error: run %s of job %s has not finished yet. See 'hostwolf apps jobs logs'.", exec, str(j.task, "name"))}
}
