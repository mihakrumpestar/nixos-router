package collector

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

const (
	maxReportBytes = 256 << 10
	maxReports     = 32
)

type reportFile struct {
	cursor    logCursor
	valid     bool
	last      status.Report
	rawBytes  int // costs of the last good report, not the latest attempt
	endpoints int
}

func (c *collector) updateReports(root string, now int64) {
	if c.reportFiles == nil {
		// Inventory is fixed at startup. Bound the total input to 8 MiB
		// deterministically, even if a config bypasses module validation.
		c.reportFiles = make(map[string]*reportFile)
		c.Reports = make(map[string]status.Report)
		for _, id := range slices.Sorted(maps.Keys(c.Devices)) {
			if c.Devices[id].Interval > 0 && filepath.IsLocal(id) && filepath.Base(id) == id {
				c.reportFiles[id] = new(reportFile)
				if len(c.reportFiles) == maxReports {
					break
				}
			}
		}
	}
	// Bound both the snapshot input and the rows it can expand into on the
	// dashboard. Reconsider whole cached reports in the same order each tick.
	bytesLeft, portsLeft, endpointsLeft := 512<<10, 1024, 8192
	for _, id := range slices.Sorted(maps.Keys(c.reportFiles)) {
		file := c.reportFiles[id]
		d := c.Devices[id]
		maxAge := 2*int64(d.Interval) + 30
		ok := file.refresh(filepath.Join(root, "router-poll-"+id), d.IP, now, maxAge)
		file.last.Stale = !ok || now < file.last.Observed || now-file.last.Observed > maxAge
		if file.last.Stale {
			file.last.Rates = nil
		}
		r := file.last
		if r.Version == 0 || file.rawBytes > bytesLeft || len(r.Ports) > portsLeft || file.endpoints > endpointsLeft {
			delete(c.Reports, id)
			continue
		}
		bytesLeft -= file.rawBytes
		portsLeft -= len(r.Ports)
		endpointsLeft -= file.endpoints
		c.Reports[id] = r
	}
}

func (r *reportFile) refresh(dir, ip string, now, maxAge int64) bool {
	info, err := os.Lstat(dir)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// DynamicUser can place preserved runtime directories under
		// /run/private. Only accept that exact same-name mapping.
		private := filepath.Join(filepath.Dir(dir), "private")
		name := filepath.Base(dir)
		target, err := os.Readlink(dir)
		dir = filepath.Join(private, name)
		if err != nil || (target != dir && target != filepath.Join("private", name)) {
			return false
		}
		if parent, err := os.Lstat(private); err != nil || !parent.IsDir() {
			return false
		}
		info, err = os.Lstat(dir)
		if err != nil {
			return false
		}
	}
	if !info.IsDir() {
		return false
	}
	f, err := openLog(filepath.Join(dir, "report.json"))
	if err != nil {
		return false
	}
	defer f.Close()
	if r.cursor.unchanged(f) {
		return r.valid
	}
	// Remember failed generations too, but never retain their bytes or
	// replace a previous good observation with a partial decode.
	r.cursor.info, r.valid = f.info, false
	observed := f.info.ModTime().Unix()
	if f.info.Size() <= 0 || f.info.Size() > maxReportBytes || observed <= 0 || observed > now+1 {
		return false
	}
	data := make([]byte, f.info.Size())
	if _, err := f.ReadAt(data, 0); err != nil {
		return false
	}
	if f.info, err = f.Stat(); err != nil || !r.cursor.unchanged(f) {
		return false
	}
	report, ok := decodeReport(data, ip)
	if !ok {
		return false
	}
	report.Observed = observed
	report.Rates = reportRates(r.last, report, maxAge)
	r.last, r.valid = report, true
	r.rawBytes = len(data)
	r.endpoints = len(report.Clients)
	for _, port := range report.Ports {
		r.endpoints += len(port.MACs)
	}
	return true
}

// Only a new file generation advances the baseline, never a collector tick.
func reportRates(prev, curr status.Report, maxAge int64) map[string]status.PortRate {
	elapsed := curr.Observed - prev.Observed
	if prev.Stale || elapsed <= 0 || elapsed > maxAge || len(prev.Ports) == 0 || len(curr.Ports) == 0 ||
		prev.MAC != curr.MAC || prev.IP != curr.IP || prev.Hostname != curr.Hostname || prev.Model != curr.Model {
		return nil
	}
	seconds := float64(elapsed)
	bits := func(before, after *uint64) *float64 {
		if before == nil || after == nil || *after < *before {
			return nil
		}
		return new(float64(*after-*before) * 8 / seconds)
	}
	previous := make(map[string]*status.Port, len(prev.Ports))
	for i := range prev.Ports {
		p := &prev.Ports[i]
		if p.Up == nil || *p.Up {
			previous[p.Name] = p
		}
	}
	var rates map[string]status.PortRate
	for _, p := range curr.Ports {
		old := previous[p.Name]
		if old == nil || (p.Up != nil && !*p.Up) {
			continue
		}
		rx, tx := bits(old.RXBytes, p.RXBytes), bits(old.TXBytes, p.TXBytes)
		if rx == nil && tx == nil {
			continue
		}
		if rates == nil {
			rates = make(map[string]status.PortRate)
		}
		rates[p.Name] = status.PortRate{RX: rx, TX: tx, Seconds: seconds}
	}
	return rates
}

// Stop before a small array of empty objects can expand into many MiB of
// zero-valued structs. Leave decoding of allowed elements to the typed decoder.
func limitEntries[T any](limit int64) *json.Unmarshalers {
	return json.UnmarshalFromFunc(func(d *jsontext.Decoder, _ *T) error {
		if _, n := d.StackIndex(d.StackDepth()); n >= limit {
			return errors.New("too many report entries")
		}
		return errors.ErrUnsupported
	})
}

var reportLimits = json.WithUnmarshalers(json.JoinUnmarshalers(
	limitEntries[status.Port](256), limitEntries[status.Client](1024),
))

func decodeReport(data []byte, ip string) (status.Report, bool) {
	// Shadow collector-only fields so even explicit zero or null is rejected.
	var input struct {
		status.Report
		Observed jsontext.Value `json:"observed"`
		Stale    jsontext.Value `json:"stale"`
		Rates    jsontext.Value `json:"rates"`
	}
	if err := json.Unmarshal(data, &input, json.RejectUnknownMembers(true), reportLimits); err != nil ||
		input.Observed != nil || input.Stale != nil || input.Rates != nil || !validReport(&input.Report, ip) {
		return status.Report{}, false
	}
	return input.Report, true
}

func validReport(r *status.Report, ip string) bool {
	if r.Version != 1 || !reportIP(r.IP) || (r.IP != "" && ip != "" && r.IP != ip) ||
		(r.MAC != "" && !normalizeMAC(&r.MAC)) || !reportLabels(r.Hostname, r.Model, r.Firmware) ||
		!percentage(r.CPU) || !percentage(r.Memory) || len(r.Stats) > 32 {
		return false
	}
	for k, v := range r.Stats {
		if strings.TrimSpace(k) == "" || !reportLabels(k, v) {
			return false
		}
	}
	seen := make(map[string]bool)
	remaining := 4096
	for i := range r.Ports {
		p := &r.Ports[i]
		if strings.TrimSpace(p.Name) == "" || seen[p.Name] || !reportLabels(p.Name, p.Label, p.Mode) ||
			!reportText(p.VLANs, 512) || p.SpeedMbps < 0 || len(p.MACs) > remaining ||
			(p.PeerMAC != "" && !normalizeMAC(&p.PeerMAC)) {
			return false
		}
		seen[p.Name] = true
		remaining -= len(p.MACs)
		for j := range p.MACs {
			if !normalizeMAC(&p.MACs[j]) {
				return false
			}
		}
	}
	for i := range r.Clients {
		c := &r.Clients[i]
		if !normalizeMAC(&c.MAC) || !reportIP(c.IP) || !reportLabels(c.Hostname, c.Port) || c.VLAN < 0 || c.VLAN > 4094 {
			return false
		}
	}
	return true
}

func percentage(v *int) bool {
	return v == nil || (*v >= 0 && *v <= 100)
}

func reportIP(s string) bool {
	if s == "" {
		return true
	}
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast()
}

func normalizeMAC(s *string) bool {
	mac, err := net.ParseMAC(*s)
	if err != nil || !validMAC(mac) {
		return false
	}
	*s = mac.String()
	return true
}

var urlPattern = regexp.MustCompile(`//|(?i)\b[a-z][a-z0-9+.-]*:\S`)

func reportText(s string, maxBytes int) bool {
	if len(s) > maxBytes || strings.ContainsAny(s, `<>\`) || urlPattern.MatchString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func reportLabels(labels ...string) bool {
	for _, label := range labels {
		if !reportText(label, 128) {
			return false
		}
	}
	return true
}
