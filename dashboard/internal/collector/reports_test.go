package collector

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func writeReport(t *testing.T, root, id, text string, at int64) string {
	t.Helper()
	dir := filepath.Join(root, "router-poll-"+id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "report.json")
	writeLog(t, path+".new", text)
	stamp := time.Unix(at, 0)
	if err := os.Chtimes(path+".new", stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDecodeReport(t *testing.T) {
	const sample = `{
		"version":1,"model":"SW 24","firmware":"V1.0 (build 2)","hostname":"edge",
		"ip":"192.0.2.1","mac":"02-AA-00-00-00-01","cpu":100,"memory":0,
		"ports":[{"name":"Gi1/0/1","mode":"trunk","up":false,"speedMbps":2500,
			"vlans":"1, 3-5","macs":["02:BB:00:00:00:02"],"peerMac":"02:CC:00:00:00:03",
			"rxBytes":18446744073709551615,"txPackets":0}],
		"clients":[{"mac":"02:DD:00:00:00:04","ip":"192.0.2.2","port":"5 GHz","vlan":4094}],
		"stats":{"Uptime":"2 days 11:24:01"}
	}`
	r, ok := decodeReport([]byte(sample), "192.0.2.1")
	if !ok || r.MAC != "02:aa:00:00:00:01" || r.Clients[0].MAC != "02:dd:00:00:00:04" ||
		r.Ports[0].MACs[0] != "02:bb:00:00:00:02" || r.Ports[0].PeerMAC != "02:cc:00:00:00:03" ||
		*r.Ports[0].RXBytes != ^uint64(0) || *r.Ports[0].Up || *r.Ports[0].TXPackets != 0 {
		t.Fatalf("decoded report: %+v, ok=%t", r, ok)
	}
}

func TestRejectInvalidReports(t *testing.T) {
	for _, invalid := range []string{
		`{}`, `{"version":2}`, `{"version":1} {}`, `{"version":1,"version":1}`,
		`{"version":1,"observed":0}`, `{"version":1,"stale":false}`, `{"version":1,"observed":null}`,
		`{"version":1,"rates":null}`, `{"version":1,"rates":{"LAN":{"rx":8,"seconds":1}}}`,
		`{"version":1,"url":"https://example.test"}`, `{"version":1,"ports":[{"name":"1","password":"x"}]}`,
		`{"version":1,"ip":"192.0.2.2"}`, `{"version":1,"mac":"00:00:00:00:00:00"}`,
		`{"version":1,"cpu":101}`, `{"version":1,"memory":-1}`, `{"version":1,"hostname":"bad\nname"}`,
		`{"version":1,"stats":{"x":"https://example.test"}}`, `{"version":1,"stats":{"//site":"x"}}`,
		`{"version":1,"ports":[{"name":"p","label":"<html>"}]}`, `{"version":1,"ports":[{}]}`,
		`{"version":1,"ports":[{"name":"p"},{"name":"p"}]}`, `{"version":1,"ports":[{"name":"p","rxBytes":-1}]}`,
		`{"version":1,"ports":[{"name":"p","speedMbps":-1}]}`, `{"version":1,"ports":[{"name":"p","peerMac":"x"}]}`,
		`{"version":1,"ports":[{"name":"p","macs":["ff:ff:ff:ff:ff:ff"]}]}`,
		`{"version":1,"clients":[{}]}`, `{"version":1,"clients":[{"mac":"02:00:00:00:00:01","vlan":4095}]}`,
		`{"version":1,"clients":[{"mac":"02:00:00:00:00:01","ip":"::1"}]}`,
		`{"version":1,"clients":[{"mac":"02:00:00:00:00:01","ip":"224.0.0.1"}]}`,
		`{"version":1,"firmware":"` + strings.Repeat("x", 129) + `"}`,
		`{"version":1,"ports":[{"name":"p","vlans":"` + strings.Repeat("1", 513) + `"}]}`,
	} {
		if _, ok := decodeReport([]byte(invalid), "192.0.2.1"); ok {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestReportCounts(t *testing.T) {
	for _, tc := range []struct {
		format, item string
		count        int
	}{
		{`{"version":1,"ports":[%s]}`, `{"name":"p%d"}`, 256},
		{`{"version":1,"clients":[%s]}`, `{"mac":"0200.0000.%04x"}`, 1024},
		{`{"version":1,"ports":[{"name":"p","macs":[%s]}]}`, `"0200.0000.%04x"`, 4096},
		{`{"version":1,"stats":{%s}}`, `"key%d":"ok"`, 32},
	} {
		var items []string
		for i := 0; i <= tc.count; i++ {
			items = append(items, fmt.Sprintf(tc.item, i))
		}
		for _, n := range []int{tc.count, tc.count + 1} {
			data := fmt.Sprintf(tc.format, strings.Join(items[:n], ","))
			if _, ok := decodeReport([]byte(data), ""); ok != (n == tc.count) {
				t.Errorf("%d entries in %s: accepted=%t", n, tc.format, ok)
			}
		}
	}
}

func TestReportLifecycle(t *testing.T) {
	dir := t.TempDir()
	const first = `{"version":1,"hostname":"edge","cpu":0}`
	var c collector
	c.Devices = map[string]status.Device{
		"sw": {Interval: 30}, "ap": {Interval: 60}, "missing": {Interval: 30}, "off": {},
	}
	writeReport(t, dir, "off", first, 1000)
	writeReport(t, dir, "sw", first, 1000)
	writeReport(t, dir, "ap", first, 1000)
	c.updateReports(dir, 1090)
	sw := c.Reports["sw"]
	if len(c.Reports) != 2 || sw.Observed != 1000 || sw.Stale || sw.CPU == nil || *sw.CPU != 0 {
		t.Fatalf("first reports: %+v", c.Reports)
	}
	c.updateReports(dir, 1091)
	if got := c.Reports["sw"]; !got.Stale || got.CPU != sw.CPU || c.Reports["ap"].Stale {
		t.Fatalf("cached observations did not age independently: %+v", c.Reports)
	}
	// Same size and timestamp but a new inode must refresh the cache.
	writeReport(t, dir, "ap", `{"version":1,"hostname":"wifi","cpu":7}`, 1000)
	writeReport(t, dir, "sw", `{"version":1,"hostname":"core"}`, 1092)
	c.updateReports(dir, 1092)
	if c.Reports["ap"].Hostname != "wifi" || c.Reports["sw"].Stale {
		t.Fatalf("replacement not observed: %+v", c.Reports)
	}
	path := writeReport(t, dir, "sw", `{"version":1,"hostname":"bad","secret":"no"}`, 1093)
	for _, now := range []int64{1093, 1094, 1095} {
		if now == 1095 {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		c.updateReports(dir, now)
		sw = c.Reports["sw"]
		if !sw.Stale || sw.Hostname != "core" || sw.Observed != 1092 || c.Reports["ap"].Stale {
			t.Fatalf("bad or missing update at %d: %+v", now, c.Reports)
		}
	}
}

func TestReportPortRates(t *testing.T) {
	dir := t.TempDir()
	var c collector
	c.Devices = map[string]status.Device{"ap": {Interval: 30}}
	writeReport(t, dir, "ap", `{"version":1,"ports":[
		{"name":"LAN","up":true,"rxBytes":18446744073709551515,"txBytes":42},
		{"name":"radio","txBytes":7},
		{"name":"packets","rxPackets":12},
		{"name":"old","rxBytes":1}
	]}`, 1000)
	c.updateReports(dir, 1002)
	if len(c.Reports["ap"].Rates) != 0 {
		t.Fatal("first report produced rates")
	}
	c.updateReports(dir, 1031)
	writeReport(t, dir, "ap", `{"version":1,"ports":[
		{"name":"radio","rxBytes":42,"txBytes":17},
		{"name":"LAN","rxBytes":18446744073709551615,"txBytes":42},
		{"name":"packets","rxPackets":24},
		{"name":"OLD","rxBytes":5}
	]}`, 1032)
	for _, now := range []int64{1034, 1035, 1122} {
		c.updateReports(dir, now)
		rates := c.Reports["ap"].Rates
		lan, radio := rates["LAN"], rates["radio"]
		if len(rates) != 2 || lan.Seconds != 32 || lan.RX == nil || *lan.RX != 25 || lan.TX == nil || *lan.TX != 0 ||
			radio.Seconds != 32 || radio.RX != nil || radio.TX == nil || *radio.TX != 2.5 {
			t.Fatalf("unexpected rates at %d: %+v", now, rates)
		}
	}
	c.updateReports(dir, 1123)
	if r := c.Reports["ap"]; !r.Stale || len(r.Rates) != 0 {
		t.Fatalf("stale report retained rates: %+v", r)
	}
}

func TestReportRateContinuity(t *testing.T) {
	dir := t.TempDir()
	var c collector
	c.Devices = map[string]status.Device{"sw": {Interval: 30}}
	report := func(mac, bytes int, up bool) string {
		return fmt.Sprintf(`{"version":1,"mac":"02:00:00:00:00:%02x","ports":[{"name":"p","rxBytes":%d,"up":%t}]}`, mac, bytes, up)
	}
	for _, step := range []struct {
		name         string
		at, now      int64
		data         string
		stale, hasRX bool
	}{
		{"first", 1000, 1000, report(1, 10, true), false, false},
		{"second", 1030, 1030, report(1, 20, true), false, true},
		{"invalid replacement", 1040, 1040, `{}`, true, false},
		{"new baseline", 1060, 1060, report(1, 30, true), false, false},
		{"recovered", 1090, 1090, report(1, 40, true), false, true},
		{"down", 1120, 1120, report(1, 50, false), false, false},
		{"up again", 1150, 1150, report(1, 60, true), false, false},
		{"new device", 1180, 1180, report(2, 70, true), false, false},
		{"counter reset", 1210, 1210, report(2, 5, true), false, false},
		{"same timestamp", 1210, 1211, report(2, 6, true), false, false},
		{"older timestamp", 1209, 1212, report(2, 7, true), false, false},
		{"long gap", 1300, 1300, report(2, 8, true), false, false},
		{"stale replacement", 1330, 1421, report(2, 9, true), true, false},
		{"after stale", 1390, 1422, report(2, 10, true), false, false},
		{"fresh pair", 1423, 1423, report(2, 11, true), false, true},
	} {
		writeReport(t, dir, "sw", step.data, step.at)
		c.updateReports(dir, step.now)
		r := c.Reports["sw"]
		if r.Stale != step.stale || (r.Rates["p"].RX != nil) != step.hasRX || (!step.hasRX && len(r.Rates) != 0) {
			t.Fatalf("%s: stale=%t rates=%+v", step.name, r.Stale, r.Rates)
		}
	}
}

func TestReportFileBounds(t *testing.T) {
	dir := t.TempDir()
	var c collector
	c.Devices = map[string]status.Device{
		"ok": {Interval: 30}, "big": {Interval: 30}, "future": {Interval: 30},
		"link": {Interval: 30}, "alias": {Interval: 30}, "bad/../other": {Interval: 30},
	}
	const small = `{"version":1}`
	exact := small + strings.Repeat(" ", 256*1024-len(small))
	path := writeReport(t, dir, "ok", exact, 1000)
	writeReport(t, dir, "big", exact+" ", 1000)
	writeReport(t, dir, "future", small, 2000)
	writeReport(t, dir, "bad/../other", small, 1000)
	if err := os.Mkdir(filepath.Join(dir, "router-poll-link"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "router-poll-link", "report.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(path), filepath.Join(dir, "router-poll-alias")); err != nil {
		t.Fatal(err)
	}
	c.updateReports(dir, 1000)
	if len(c.Reports) != 1 || c.Reports["ok"].Observed != 1000 {
		t.Fatalf("unexpected reports: %+v", c.Reports)
	}
	stamp := time.Unix(1001, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	c.updateReports(dir, 1001)
	if c.Reports["ok"].Observed != 1001 {
		t.Fatal("mtime-only change missed")
	}
}

func TestReportInventoryLimit(t *testing.T) {
	dir := t.TempDir()
	var c collector
	c.Devices = make(map[string]status.Device)
	for i := 0; i < 33; i++ {
		id := fmt.Sprintf("sw-%02d", i)
		c.Devices[id] = status.Device{Interval: 30}
		writeReport(t, dir, id, `{"version":1}`, 1000)
	}
	c.updateReports(dir, 1000)
	if len(c.Reports) != 32 || c.Reports["sw-32"].Version != 0 {
		t.Fatalf("expected the first 32 devices, got %+v", c.Reports)
	}
}

func TestPublishedReportBudget(t *testing.T) {
	const empty = `{"version":1}`
	padded := func(n int) string { return empty + strings.Repeat(" ", n-len(empty)) }
	ports := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"name":"p%d"}`, i)
		}
		return `{"version":1,"ports":[` + strings.Join(items, ",") + `]}`
	}
	macs := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`"0200.0000.%04x"`, i)
		}
		return `{"version":1,"ports":[{"name":"p","macs":[` + strings.Join(items, ",") + `]}]}`
	}
	const client = `{"version":1,"clients":[{"mac":"02:00:00:00:00:01"}]}`
	for _, tc := range []struct {
		name, full, partial, excess, small string
	}{
		{"raw bytes", padded(128 << 10), padded(128<<10 - len(empty)), empty + " ", empty},
		{"ports", ports(256), ports(255), ports(2), ports(1)},
		{"MACs and clients", macs(2048), macs(2047), macs(2), client},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			var c collector
			c.Devices = make(map[string]status.Device)
			for id, data := range map[string]string{
				"a": tc.full, "b": tc.full, "c": tc.full, "d": tc.partial, "e": tc.excess, "f": tc.small,
			} {
				c.Devices[id] = status.Device{Interval: 30}
				writeReport(t, dir, id, data, 1000)
			}
			// Only the smaller final report fits after a-d. A failed
			// update must still charge the full last-good report's cost.
			c.updateReports(dir, 1000)
			if len(c.Reports) != 5 || c.Reports["e"].Version != 0 || c.Reports["f"].Version != 1 {
				t.Fatal("did not skip the first over-budget report")
			}
			writeReport(t, dir, "a", `{}`, 1001)
			c.updateReports(dir, 1001)
			if !c.Reports["a"].Stale || c.Reports["e"].Version != 0 || c.Reports["f"].Version != 1 {
				t.Fatal("invalid update changed the last-good budget")
			}
			writeReport(t, dir, "e", tc.small, 1002)
			c.updateReports(dir, 1002)
			if c.Reports["e"].Observed != 1002 || c.Reports["f"].Version != 0 {
				t.Fatal("smaller replacement did not reclaim its place in sorted order")
			}
			writeReport(t, dir, "a", empty, 1003)
			c.updateReports(dir, 1003)
			if len(c.Reports) != 6 || c.Reports["f"].Observed != 1000 {
				t.Fatal("cached report did not return after space became available")
			}
		})
	}
}

func TestPrivateRuntimeDirectories(t *testing.T) {
	root := t.TempDir()
	private := filepath.Join(root, "private")
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	var c collector
	c.Devices = map[string]status.Device{
		"ap": {Interval: 30}, "sw": {Interval: 30}, "alias": {Interval: 30},
		"chain": {Interval: 30}, "file": {Interval: 30},
	}
	ap := writeReport(t, private, "ap", `{"version":1}`, 1000)
	writeReport(t, private, "sw", `{"version":1}`, 1000)
	link(filepath.Dir(ap), filepath.Join(root, "router-poll-ap"))
	link("private/router-poll-sw", filepath.Join(root, "router-poll-sw"))
	link(filepath.Dir(ap), filepath.Join(root, "router-poll-alias"))
	link(filepath.Dir(ap), filepath.Join(private, "router-poll-chain"))
	link("private/router-poll-chain", filepath.Join(root, "router-poll-chain"))
	if err := os.Mkdir(filepath.Join(private, "router-poll-file"), 0700); err != nil {
		t.Fatal(err)
	}
	link(ap, filepath.Join(private, "router-poll-file", "report.json"))
	link("private/router-poll-file", filepath.Join(root, "router-poll-file"))
	c.updateReports(root, 1000)
	if len(c.Reports) != 2 || c.Reports["ap"].Observed != 1000 || c.Reports["sw"].Observed != 1000 {
		t.Fatalf("unexpected private runtime reports: %+v", c.Reports)
	}
	if err := os.Rename(private, private+"-real"); err != nil {
		t.Fatal(err)
	}
	link(private+"-real", private)
	c.updateReports(root, 1001)
	if !c.Reports["ap"].Stale || !c.Reports["sw"].Stale {
		t.Fatal("followed a symlink for the private parent")
	}
}
