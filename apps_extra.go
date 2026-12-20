package main

import (
	"net/url"
	"strconv"
	"strings"
)

func appsResourceReadCmd(resource string, server bool) *Command {
	name := resource
	if server {
		name = "metrics"
	}
	cmd := &Command{Name: name, Short: "Read " + resource, Args: "<name>", MinArgs: 1, MaxArgs: 1}
	if resource == "metrics" {
		cmd.Flags = func(f *flagSet) {
			f.Int("minutes", 10, "History in minutes (1-1440)")
			f.Bool("disk", false, "Include disk use: the average, the percent an alert opens above, and the percent a new deploy is refused above")
			if !server { // network and storage are histories of an application; the server endpoint refuses them
				f.Bool("network", false, "Include the network history: bytes per second received and sent by the app's containers (average, and the readable summary)")
				f.Bool("storage", false, "Include the app's disk space: what its containers wrote to their own layer and the size of their named volumes (latest, and the readable summary)")
			}
		}
	}
	cmd.Run = func(c *Ctx) error {
		cl, err := c.apps()
		if err != nil {
			return err
		}
		var obj any
		if server {
			obj, err = resolvePurchased(cl, c.Arg(0))
		} else {
			obj, err = resolveApp(cl, c.Arg(0))
		}
		if err != nil {
			return err
		}
		id := str(obj, "uuid")
		prefix := "/applications/"
		if server {
			prefix = "/servers/"
			id = firstNonEmpty(str(obj, "server_uuid"), id)
		}
		var q url.Values
		// Only the application command defines --network and --storage (the flag set panics on an undefined flag).
		network, storage := resource == "metrics" && !server && c.Bool("network"), resource == "metrics" && !server && c.Bool("storage")
		if resource == "metrics" {
			n := c.Int("minutes")
			if n < 1 || n > 1440 {
				return usagef("--minutes must be from 1 to 1440")
			}
			q = url.Values{"minutes": {strconv.Itoa(n)}}
			var include []string
			if c.Bool("disk") {
				include = append(include, "disk")
			}
			if network {
				include = append(include, "network")
			}
			if storage {
				include = append(include, "storage")
			}
			if len(include) > 0 {
				q.Set("include", strings.Join(include, ","))
			}
		}
		d, err := cl.Get(prefix+pe(id)+"/"+resource, q)
		if err != nil {
			return err
		}
		if resource == "metrics" && !c.JSON {
			// The answer on stdout is always JSON a script can parse; the readable summary is a note on stderr.
			if c.Bool("disk") {
				printDiskLines(c, d)
			}
			if network {
				printNetworkLines(c, d)
			}
			if storage {
				printStorageLines(c, d)
			}
		}
		return printJSON(c, d)
	}
	return cmd
}

// seriesKind says what a history field of the answer holds: "null" when the metrics agent on the server does not
// record it yet (or the answer has no such field), "empty" when it records it but has no sample in the window.
func seriesKind(d any, key string) string {
	switch t := field(d, key).(type) {
	case nil:
		return "null"
	case []any:
		if len(t) == 0 {
			return "empty"
		}
	}
	return "data"
}

func sizeOrNA(d any, path string) string {
	f, ok := num(d, path)
	if !ok {
		return "n/a (no sample yet)"
	}
	return bytesHuman(f)
}

func printNetworkLines(c *Ctx, d any) {
	switch seriesKind(d, "network_rx") {
	case "null":
		c.Info("Network history is not recorded on this server yet. The metrics agent updates on its own; the history starts after that.")
	case "empty":
		c.Info("No network traffic recorded in this range yet.")
	default:
		c.Info("Network average: %s/s received, %s/s sent.", sizeOrNA(d, "network_rx_avg"), sizeOrNA(d, "network_tx_avg"))
	}
}

func printStorageLines(c *Ctx, d any) {
	switch seriesKind(d, "storage_writable_layer") {
	case "null":
		c.Info("Disk space history is not recorded on this server yet. The metrics agent updates on its own; the history starts after that.")
	case "empty":
		c.Info("No disk space recorded in this range yet.")
	default:
		c.Info("Disk space: writable layer %s, named volumes %s.", sizeOrNA(d, "storage_writable_layer_last"), sizeOrNA(d, "storage_volumes_last"))
	}
}

func printDiskLines(c *Ctx, d any) {
	c.Info("Disk average: %s", percentOrNA(d, "disk_avg"))
	c.Info("An alert opens above %s.", percentOrNA(d, "disk_alert_percent"))
	c.Info("New deploys are refused above %s.", percentOrNA(d, "disk_deploy_guard_percent"))
}

func percentOrNA(v any, path string) string {
	f, ok := num(v, path)
	if !ok {
		return "n/a"
	}
	return strconv.FormatFloat(f, 'f', -1, 64) + "%"
}

func appsDeploymentCancelCmd() *Command {
	return &Command{Name: "cancel", Short: "Cancel a deployment", Args: "<deployment>", MinArgs: 1, MaxArgs: 1, Run: func(c *Ctx) error {
		cl, err := c.apps()
		if err != nil {
			return err
		}
		r, err := cl.Do(Req{Method: "POST", Path: "/deployments/" + pe(c.Arg(0)) + "/cancel"})
		if err != nil {
			return err
		}
		if c.JSON {
			return printJSON(c, r.Data)
		}
		c.Println(firstNonEmpty(str(r.Data, "message"), "Deployment cancellation requested."))
		return nil
	}}
}
