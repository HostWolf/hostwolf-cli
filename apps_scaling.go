package main

import (
	"encoding/json"
	"strings"
)

func resolveScalingApp(c *Ctx, cl *Client) (any, error) {
	a, err := resolveApp(cl, c.Arg(0))
	if err != nil {
		return nil, err
	}
	if c.String("worker") != "" {
		return resolveWorker(cl, a, c.String("worker"))
	}
	return a, nil
}
func scalingTriggerFlags(f *flagSet) {
	f.String("triggers", "", "Enabled triggers, comma separated: cpu,memory,queue,signal (empty disables all)")
	f.Int("scale-up-memory", 0, "Add a copy above this memory %")
	f.Int("scale-down-memory", 0, "Allow removing a copy below this memory %")
	f.Int("queue-jobs-per-copy", 0, "Add a copy above this many waiting jobs per copy")
	f.String("queue", "", `Redis queue configuration as JSON: {"database_id":"uuid","preset":"rq|sidekiq|celery|bullmq|laravel|custom","name":"default","kind":"list","prefix":"my-app-database-"} (prefix is for Laravel only; left out it is worked out from the app)`)
}
func scalingTriggerBody(c *Ctx, body map[string]any) error {
	if c.IsSet("triggers") {
		triggers := map[string]bool{"cpu": false, "memory": false, "queue": false, "signal": false}
		if c.String("triggers") != "" {
			for _, key := range strings.Split(c.String("triggers"), ",") {
				key = strings.TrimSpace(key)
				if _, ok := triggers[key]; !ok {
					return usagef("unknown trigger %q", key)
				}
				triggers[key] = true
			}
		}
		body["triggers"] = triggers
	}
	for _, key := range []string{"scale-up-memory", "scale-down-memory", "queue-jobs-per-copy"} {
		if c.IsSet(key) {
			body[strings.ReplaceAll(key, "-", "_")] = c.Int(key)
		}
	}
	if c.IsSet("queue") {
		var queue map[string]any
		if err := json.Unmarshal([]byte(c.String("queue")), &queue); err != nil || queue == nil {
			return usagef("--queue must be a JSON object")
		}
		for source, target := range map[string]string{"database_id": "queue_database_id", "preset": "queue_library", "name": "queue_name", "kind": "queue_kind", "prefix": "queue_prefix"} {
			if value, exists := queue[source]; exists {
				body[target] = value
			}
		}
	}
	return nil
}

// scaleBlockedText is the status's scale_blocked in words ("region_sold_out in nuremberg until 2026-11-25T10:10:00Z"),
// or "" when nothing blocks scaling or the API does not send the field.
func scaleBlockedText(d any) string {
	b := field(d, "status.scale_blocked")
	if b == nil {
		return ""
	}
	text := firstNonEmpty(str(b, "reason"), "scale_blocked") + " in " + str(b, "region")
	if until := str(b, "until"); until != "" {
		text += " until " + until
	}
	return text
}
func appsScaleSignalCmd() *Command {
	return &Command{Name: "signal", Short: "Ask for more, fewer or a target number of copies (expires after five minutes)", Args: "<app>", MinArgs: 1, MaxArgs: 1,
		Flags: func(f *flagSet) {
			f.String("worker", "", "Worker name or uuid (omit for web app)")
			f.String("want", "", "more, less or hold")
			f.Int("copies", 0, "Target copies (within the configured min/max)")
		},
		Run: func(c *Ctx) error {
			if c.IsSet("want") == c.IsSet("copies") {
				return usagef("pass exactly one of --want more|less|hold or --copies N")
			}
			body := map[string]any{}
			if c.IsSet("want") {
				want := c.String("want")
				if want != "more" && want != "less" && want != "hold" {
					return usagef("--want must be more, less or hold")
				}
				body["want"] = want
			} else {
				if c.Int("copies") < 1 {
					return usagef("--copies must be at least 1")
				}
				body["copies"] = c.Int("copies")
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			a, err := resolveScalingApp(c, cl)
			if err != nil {
				return err
			}
			r, err := cl.Do(Req{Method: "POST", Path: "/applications/" + pe(str(a, "uuid")) + "/autoscaling/signal", Body: body})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Println(firstNonEmpty(str(r.Data, "message"), "Scaling signal accepted for five minutes."))
			return nil
		},
	}
}
