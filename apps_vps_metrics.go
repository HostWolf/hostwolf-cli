package main

import (
	"fmt"
	"math"
	"net/url"
	"strings"
)

// ---- VPS metrics ------------------------------------------------------------------------

var vpsMetricsRanges = []string{"1h", "24h", "7d"}

func appsVPSMetricsCmd() *Command {
	return &Command{
		Name: "metrics", Aliases: []string{"stats"}, Short: "Show CPU, memory, disk and network of a VPS: latest values and min, average, max over a range", Args: "<vps>", MinArgs: 1, MaxArgs: 1,
		Long: `Shows what the agent on the VPS measured: the latest value of each series and
the smallest, average and largest bucket value over the range. The numbers mean
the same on every VPS: CPU is the percent of all cores in use, memory the
percent in use without the file cache, disk the percent used of the root
filesystem, and network the bytes per second on the public interfaces.

--range is 1h (one point per minute, the default), 24h (one per 6 minutes) or
7d (one per 42 minutes). A period without a sample is a gap, not a zero: the
VPS was off or its agent was silent. --json prints the answer as it came, with
every point, for your own graphs.`,
		Examples: []string{"hostwolf apps vps metrics my-vps", "hostwolf apps vps metrics my-vps --range 7d", "hostwolf apps vps metrics my-vps --range 24h --json"},
		Flags: func(f *flagSet) {
			f.String("range", "1h", "How far back: 1h, 24h or 7d")
		},
		Run: func(c *Ctx) error {
			rng := strings.TrimSpace(c.String("range"))
			ok := false
			for _, r := range vpsMetricsRanges {
				ok = ok || r == rng
			}
			if !ok {
				return usagef("--range must be one of %s", strings.Join(vpsMetricsRanges, ", "))
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			v, err := resolveVPS(cl, c.Arg(0))
			if err != nil {
				return err
			}
			d, err := cl.Get("/hostwolf/vps/"+pe(str(v, "uuid"))+"/metrics", url.Values{"range": {rng}})
			if err != nil {
				return vpsError(err, v)
			}
			if c.JSON {
				return printJSON(c, d)
			}
			step, _ := num(d, "step_seconds")
			c.Printf("%s, last %s (one point per %s)\n", vpsLabel(v), firstNonEmpty(str(d, "range"), rng), durationText(step))
			if boolean(d, "agent_online") {
				c.Printf("Agent: reporting now\n")
			} else {
				c.Printf("Agent: not reporting now\n")
			}
			latest := field(d, "latest")
			if latest == nil {
				c.Printf("No sample yet: the agent on the VPS has not reported a measurement.\n")
				return nil
			}
			c.Printf("Latest sample: %s", firstNonEmpty(str(latest, "at"), "-"))
			if total, ok := num(latest, "disk_total"); ok && total > 0 {
				c.Printf(" (root disk %s)", bytesText(total))
			}
			c.Printf("\n\n")
			series := []struct {
				key, label string
				bytes      bool
			}{{"cpu", "CPU", false}, {"mem", "MEMORY", false}, {"disk", "DISK", false}, {"net_rx", "NET IN", true}, {"net_tx", "NET OUT", true}}
			var rows [][]string
			for _, s := range series {
				show := func(f float64) string {
					if s.bytes {
						return bytesText(f) + "/s"
					}
					return fmt.Sprintf("%.1f%%", f)
				}
				now := "-"
				if f, ok := num(latest, s.key); ok {
					now = show(f)
				}
				lo, avg, hi := "-", "-", "-"
				if mn, a, mx, ok := vpsSeriesStats(list(field(d, "series."+s.key))); ok {
					lo, avg, hi = show(mn), show(a), show(mx)
				}
				rows = append(rows, []string{s.label, now, lo, avg, hi})
			}
			table(c, []string{"METRIC", "NOW", "MIN", "AVG", "MAX"}, rows)
			return nil
		},
	}
}

// vpsSeriesStats is the smallest, mean and largest value of the points [unix time, value]; ok is false
// when the series has none (gaps are left out by the API, so every point counts).
func vpsSeriesStats(points []any) (lo, avg, hi float64, ok bool) {
	lo, hi = math.Inf(1), math.Inf(-1)
	var sum float64
	n := 0
	for _, p := range points {
		pair, _ := p.([]any)
		if len(pair) != 2 {
			continue
		}
		f, good := numberOf(pair[1])
		if !good {
			continue
		}
		lo, hi, sum, n = math.Min(lo, f), math.Max(hi, f), sum+f, n+1
	}
	if n == 0 {
		return 0, 0, 0, false
	}
	return lo, sum / float64(n), hi, true
}

func numberOf(v any) (float64, bool) {
	return num(map[string]any{"v": v}, "v")
}

// bytesText writes a byte count with a decimal unit: 18240 -> 18.2 KB.
func bytesText(b float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for b >= 1000 && i < len(units)-1 {
		b /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", b)
	}
	return fmt.Sprintf("%.1f %s", b, units[i])
}

// durationText writes a bucket length: 60 -> 1 min, 2520 -> 42 min, 90 -> 90 s.
func durationText(seconds float64) string {
	if seconds >= 60 && math.Mod(seconds, 60) == 0 {
		return fmt.Sprintf("%.0f min", seconds/60)
	}
	return fmt.Sprintf("%.0f s", seconds)
}
