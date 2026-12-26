package collector

import (
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Only the start of each file is needed, even on many-core systems.
func readProc(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return ""
	}
	return string(data)
}

// The first eight counters include guest time in user and nice already.
type cpuTicks [8]uint64

func parseCPU(stat string) *cpuTicks {
	line, _, _ := strings.Cut(stat, "\n")
	fields := strings.Fields(line)
	var ticks cpuTicks
	if len(fields) < 1+len(ticks) || fields[0] != "cpu" {
		return nil
	}
	for i := range ticks {
		n, err := strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return nil
		}
		ticks[i] = n
	}
	return &ticks
}

func (c *collector) cpuUsage(stat string) *int {
	prev := c.lastCPU
	c.lastCPU = parseCPU(stat)
	if prev == nil || c.lastCPU == nil {
		return nil
	}
	var busy, total float64
	for i, ticks := range c.lastCPU {
		if ticks < prev[i] {
			return nil
		}
		delta := float64(ticks - prev[i])
		total += delta
		if i != 3 && i != 4 { // idle and iowait
			busy += delta
		}
	}
	if total == 0 {
		return nil
	}
	pct := int(math.Round(100 * busy / total))
	return &pct
}

func memoryUsage(meminfo string) *int {
	values := make(map[string]uint64)
	for line := range strings.SplitSeq(meminfo, "\n") {
		key, value, _ := strings.Cut(line, ":")
		if key != "MemTotal" && key != "MemAvailable" {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) != 2 || fields[1] != "kB" {
			return nil
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return nil
		}
		values[key] = kb
	}
	total := values["MemTotal"]
	available, ok := values["MemAvailable"]
	if !ok || total == 0 || available > total {
		return nil
	}
	pct := int(math.Round(100 * float64(total-available) / float64(total)))
	return &pct
}

var loadDecimal = regexp.MustCompile(`^[0-9]{1,10}\.[0-9]{2}$`)

func loadAverage(loadavg string) string {
	fields := strings.Fields(loadavg)
	if len(fields) == 0 || !loadDecimal.MatchString(fields[0]) {
		return ""
	}
	return fields[0]
}
