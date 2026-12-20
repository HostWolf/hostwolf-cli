package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// databases metrics, slow-queries and slow-queries-enable: what a database used (CPU, memory, disk, connections,
// queries per second) and the statements that took longest. Tracking is on by default for new databases; one made
// before it needs it turned on once, which restarts the engine: the customer agrees with --confirm-restart.

// slowStatementWidth: a statement is cut to this many characters in the table (--json prints it in full).
const slowStatementWidth = 80

func dbMetricsCmd() *Command {
	return &Command{
		Name: "metrics", Short: "CPU, memory, disk, connections and queries per second of a database (latest, min, average, max)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `What the database used: CPU (its share of the CPU it bought, in %), memory, disk, open
connections and queries per second, each as the latest, lowest, average and highest value of the
range, next to the database's limits. One point every 5 minutes over 24h (default) or 1h, every
34 minutes over 7d. --json prints every point.`,
		Examples: []string{"hostwolf apps databases metrics shop-db", "hostwolf apps databases metrics shop-db --range 7d"},
		Flags: func(f *flagSet) {
			f.String("range", "24h", "1h, 24h or 7d")
		},
		Run: func(c *Ctx) error {
			rng := c.String("range")
			if rng != "1h" && rng != "24h" && rng != "7d" {
				return usagef("--range must be 1h, 24h or 7d")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			db, err := resolveDB(cl, c.Arg(0))
			if err != nil {
				return err
			}
			m, err := cl.Get("/managed-databases/"+pe(str(db, "uuid"))+"/metrics", url.Values{"range": {rng}})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, m)
			}
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			if str(m, "state") == "empty" {
				c.Printf("No measurements of %s yet: a new database gets its first one within about 5 minutes.\n", name)
				return nil
			}
			c.Printf("Metrics of %s over %s, one point every %s (%s to %s):\n", name, str(m, "range"), intervalText(field(m, "interval_seconds")), str(m, "from"), str(m, "to"))
			series := []struct{ label, key, unit, limit string }{
				{"CPU", "cpu_percent", "%", cpuText(field(m, "limits.cpu_millis"))},
				{"Memory", "memory_used_bytes", "bytes", limitText(field(m, "limits.memory_bytes"), "bytes")},
				{"Disk", "disk_used_bytes", "bytes", limitText(field(m, "limits.disk_bytes"), "bytes")},
				{"Connections", "connections", "count", limitText(field(m, "limits.connections"), "count")},
				{"Queries/s", "queries_per_second", "", ""},
			}
			var rows [][]string
			for _, s := range series {
				latest, low, avg, high, n := seriesStats(list(field(m, "series."+s.key)))
				if n == 0 {
					rows = append(rows, []string{s.label, "n/a", "n/a", "n/a", "n/a", s.limit})
					continue
				}
				rows = append(rows, []string{s.label, metricValue(s.unit, latest, false), metricValue(s.unit, low, false), metricValue(s.unit, avg, true), metricValue(s.unit, high, false), s.limit})
			}
			table(c, []string{"SERIES", "LATEST", "MIN", "AVG", "MAX", "LIMIT"}, rows)
			return nil
		},
	}
}

// seriesStats: the latest, lowest, average and highest of a series of {t, v} points, and how many it has.
func seriesStats(points []any) (latest, low, avg, high float64, n int) {
	for _, p := range points {
		v, ok := num(p, "v")
		if !ok {
			continue
		}
		if n == 0 || v < low {
			low = v
		}
		if n == 0 || v > high {
			high = v
		}
		latest, avg = v, avg+v
		n++
	}
	if n > 0 {
		avg /= float64(n)
	}
	return latest, low, avg, high, n
}

// metricValue prints one measurement: bytes human, counts whole (an average with one decimal), the rest as they are.
func metricValue(unit string, v float64, average bool) string {
	switch unit {
	case "bytes":
		return bytesHuman(v)
	case "count":
		if average {
			return rounded(v, 1)
		}
		return strconv.FormatInt(int64(math.Round(v)), 10)
	case "%":
		if average {
			return rounded(v, 1) + "%"
		}
		return strconv.FormatFloat(v, 'f', -1, 64) + "%"
	}
	if average {
		return rounded(v, 1)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// rounded: v with at most the given decimals, without trailing zeros (7.75 -> 7.8, 50.625 -> 50.6).
func rounded(v float64, decimals int) string {
	p := math.Pow(10, float64(decimals))
	return strconv.FormatFloat(math.Round(v*p)/p, 'f', -1, 64)
}

// limitText prints a chart ceiling ("" when unknown: null); cpuText a CPU quota in millis as 500m.
func limitText(v any, unit string) string {
	f, ok := valueNum(v)
	if !ok {
		return ""
	}
	if unit == "bytes" {
		return bytesHuman(f)
	}
	return strconv.FormatInt(int64(f), 10)
}

func cpuText(v any) string {
	f, ok := valueNum(v)
	if !ok {
		return ""
	}
	return strconv.FormatInt(int64(f), 10) + "m"
}

// valueNum reads a number already picked out of decoded JSON (json.Number, or a float from a Go map).
func valueNum(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case float64:
		return t, true
	}
	return 0, false
}

// intervalText: 300 -> 5 minutes, 2040 -> 34 minutes, 3600 -> 1 hour.
func intervalText(v any) string {
	secs, ok := valueNum(v)
	if !ok {
		return "few minutes"
	}
	if h := int(secs) / 3600; h >= 1 && int(secs)%3600 == 0 {
		if h == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", h)
	}
	if m := int(math.Round(secs / 60)); m >= 1 {
		return fmt.Sprintf("%d minutes", m)
	}
	return fmt.Sprintf("%d seconds", int(secs))
}

func dbSlowQueriesCmd() *Command {
	return &Command{
		Name: "slow-queries", Short: "The statements that took longest (a database made before tracking needs it on once: slow-queries-enable)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `The statements that took longer than the threshold (500 ms by default), most total time first:
how often each ran, its mean and longest time and when it was last seen. Only the normalised
text is kept, never a value. Tracking is on by default for new databases; one made before it
needs it turned on once (a restart): 'hostwolf apps databases slow-queries-enable'.
--threshold-ms saves a new threshold (10 to 60000) first, then lists. --json prints every
statement in full.`,
		Examples: []string{"hostwolf apps databases slow-queries shop-db", "hostwolf apps databases slow-queries shop-db --threshold-ms 250"},
		Flags: func(f *flagSet) {
			f.Int("threshold-ms", 0, "Slow from this many milliseconds (10 to 60000); saved first, then the list")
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
			base := "/managed-databases/" + pe(str(db, "uuid"))
			if c.IsSet("threshold-ms") {
				n := c.Int("threshold-ms")
				if n < 10 || n > 60000 {
					return usagef("--threshold-ms must be from 10 to 60000")
				}
				if _, err := cl.Do(Req{Method: "PUT", Path: base + "/slow-query-settings", Body: map[string]any{"threshold_ms": n}}); err != nil {
					return dbOpError(err)
				}
			}
			q, err := cl.Get(base+"/slow-queries", nil)
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, q)
			}
			return printSlowQueries(c, db, q, c.Arg(0))
		},
	}
}

// printSlowQueries: the threshold, then the statements (cut in the table). needs_enable says how to turn tracking
// on and what the restart costs; unsupported says so; unavailable is an error to retry.
func printSlowQueries(c *Ctx, db, q any, ref string) error {
	name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
	switch str(q, "state") {
	case "needs_enable":
		if needsRestart(q) {
			c.Printf("Slow query tracking is off for %s: a database made before tracking existed needs it turned on once, which restarts the database (%s).\n", name, restartCost(q))
		} else {
			c.Printf("Slow query tracking is off for %s: a database made before tracking existed needs it turned on once, without a restart.\n", name)
		}
		c.Printf("Turn it on: hostwolf apps databases slow-queries-enable %s --confirm-restart\n", ref)
		return nil
	case "unsupported":
		c.Printf("%s cannot track slow queries: its engine or cluster does not offer it.\n", name)
		return nil
	case "unavailable":
		return &ExitError{Code: exitError, Msg: fmt.Sprintf("Could not read the slow queries of %s just now: the engine did not answer. Try again in a minute.", name)}
	}
	c.Printf("Slow queries of %s, slower than %s ms (default %s ms; %s to %s ms):\n", name, str(q, "threshold_ms"), str(q, "default_threshold_ms"), str(q, "min_threshold_ms"), str(q, "max_threshold_ms"))
	var rows [][]string
	for _, it := range list(field(q, "queries")) {
		rows = append(rows, []string{str(it, "calls"), msText(it, "mean_ms"), msText(it, "max_ms"), msText(it, "total_ms"), seenText(it), statementText(it)})
	}
	if len(rows) == 0 {
		c.Printf("No statement took longer than %s ms.\n", str(q, "threshold_ms"))
		return nil
	}
	table(c, []string{"CALLS", "MEAN", "MAX", "TOTAL", "LAST SEEN", "STATEMENT"}, rows)
	return nil
}

// statementText: the statement on one line, cut to slowStatementWidth characters; a command's argument count goes along.
func statementText(it any) string {
	s := strings.Join(strings.Fields(str(it, "statement")), " ")
	if _, ok := num(it, "arguments"); ok {
		s = fmt.Sprintf("%s (%s arguments)", s, str(it, "arguments"))
	}
	if r := []rune(s); len(r) > slowStatementWidth {
		return string(r[:slowStatementWidth]) + "…"
	}
	return s
}

// seenText: when the statement was last seen ("never" when it was not).
func seenText(it any) string {
	if s := str(it, "last_seen"); s != "" {
		return s
	}
	return "never"
}

// msText prints milliseconds as 812.5ms, 2.04s or 1m37.5s (rounded to the nanosecond first: a bare conversion of
// 812.5 ms is 812499999.9 ns in floating point and would truncate to 812 ms).
func msText(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return ""
	}
	return time.Duration(math.Round(f * float64(time.Millisecond))).String()
}

// needsRestart: whether turning tracking on restarts this engine (every engine but Valkey and Redis).
func needsRestart(q any) bool { return boolean(q, "restart_required") }

// restartCost: the measured downtime of the engine's restart as "about 8 seconds", or the usual words when it was
// not measured.
func restartCost(q any) string {
	if s, ok := num(q, "restart_seconds"); ok && s > 0 {
		return fmt.Sprintf("about %d seconds", int(s))
	}
	return "a short interruption, usually under a minute"
}

func dbSlowQueriesEnableCmd() *Command {
	return &Command{
		Name: "slow-queries-enable", Short: "Turn on slow query tracking for a database made before it (one restart; --confirm-restart to go ahead)", Args: "<database>", MinArgs: 1, MaxArgs: 1,
		Long: `Turn on slow query tracking for a database made before tracking existed (new databases have
it on already). The engine restarts once to load the slow query settings, a short interruption
that is usually over within a minute; the measured time of this engine's restart is shown before
you agree. Nothing else changes. Without --confirm-restart the command refuses and nothing is
restarted. 'hostwolf apps databases slow-queries' then lists the statements.`,
		Examples: []string{"hostwolf apps databases slow-queries-enable shop-db", "hostwolf apps databases slow-queries-enable shop-db --confirm-restart"},
		Flags: func(f *flagSet) {
			f.Bool("confirm-restart", false, "The database restarts once: go ahead")
			f.String("idempotency-key", "", "Reuse on retries so it restarts only once")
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
			name := firstNonEmpty(str(db, "name"), str(db, "uuid"))
			base := "/managed-databases/" + pe(str(db, "uuid"))
			// The state first: it says whether a restart is at stake and what it costs, so the refusal can tell.
			q, err := cl.Get(base+"/slow-queries", nil)
			if err != nil {
				return err
			}
			switch str(q, "state") {
			case "on":
				return printTrackingOn(c, db, q)
			case "unsupported":
				return &ExitError{Code: exitError, Msg: fmt.Sprintf("Not done, nothing was changed: %s cannot track slow queries.", name)}
			}
			if !c.Bool("confirm-restart") {
				if c.JSON {
					if err := printJSON(c, map[string]any{"changed": false, "confirm_required": true, "state": str(q, "state"), "restart_required": boolean(q, "restart_required"), "restart_seconds": field(q, "restart_seconds"), "threshold_ms": field(q, "threshold_ms")}); err != nil {
						return err
					}
					return &ExitError{Code: exitConfirm}
				}
				if !needsRestart(q) {
					return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: turning on slow query tracking for %s changes the engine's settings; this engine needs no restart for it.\nRun the same command again with --confirm-restart to go ahead.", name)}
				}
				return &ExitError{Code: exitConfirm, Msg: fmt.Sprintf("Not done: turning on slow query tracking restarts %s once (%s).\nRun the same command again with --confirm-restart to go ahead.", name, restartCost(q))}
			}
			r, err := cl.Do(Req{Method: "POST", Path: base + "/slow-query-tracking/enable", Body: map[string]any{"confirm_restart": true}, Headers: map[string]string{"Idempotency-Key": firstNonEmpty(c.String("idempotency-key"), newUUID())}, Idempotent: true})
			if err != nil {
				return dbOpError(err)
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			if str(r.Data, "id") != "" {
				if needsRestart(q) {
					c.Printf("Turning on slow query tracking for %s: the database restarts once (%s) and shows ready again when it is back.\n", name, restartCost(q))
				} else {
					c.Printf("Turning on slow query tracking for %s: the engine loads the settings without a restart.\n", name)
				}
				kv(c, "Operation", str(r.Data, "id"))
				c.Printf("Follow it: hostwolf apps databases get %s\n", str(db, "uuid"))
				return nil
			}
			return printTrackingOn(c, db, q)
		},
	}
}

// printTrackingOn: tracking was already on, so nothing was restarted (the API's answer when it is).
func printTrackingOn(c *Ctx, db, q any) error {
	if c.JSON {
		return printJSON(c, map[string]any{"database_id": str(db, "uuid"), "state": "on", "operation": nil})
	}
	c.Printf("Slow query tracking is already on for %s (slow from %s ms); nothing was restarted.\nThe statements: hostwolf apps databases slow-queries %s\n", firstNonEmpty(str(db, "name"), str(db, "uuid")), str(q, "threshold_ms"), str(db, "uuid"))
	return nil
}
