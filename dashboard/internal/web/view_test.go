package web

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func checkView(t *testing.T, s status.Snapshot, want ...string) {
	t.Helper()
	view := newView(s)
	page, err := view.render("page", windows[0])
	if err != nil {
		t.Fatal(err)
	}
	body, err := view.render("dashboard", windows[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(page, body) || !bytes.Contains(page, []byte(`src="/live.js"`)) || bytes.Contains(body, []byte("<script")) {
		t.Error("initial page and live fragment disagree, or fragment contains script")
	}
	for _, text := range want {
		if !bytes.Contains(body, []byte(text)) {
			t.Errorf("missing %q", text)
		}
	}
}

func TestViewSnapshot(t *testing.T) {
	zero := uint64(0)
	s := status.Snapshot{
		Node: "edge-1", Mode: "ha", Uptime: 86521, Timestamp: 60.25,
		DNS:      status.DNS{Active: true, Encrypted: true, Forwarders: []string{"a", "b"}},
		Firewall: status.Firewall{DeniedInput: &zero, Forwards: []status.Forward{{Protocol: "tcp", Port: 80}}},
		DHCP: status.DHCP{
			Enabled:      true,
			Reservations: []status.Reservation{{Hostname: "lab", IP: "192.0.2.5", MAC: "AA:BB:CC:DD:EE:FF"}},
			Leases:       []status.Lease{{Hostname: "<b>lab</b>", IP: "192.0.2.5", MAC: "aa:bb:cc:dd:ee:ff", Expires: 120}},
		},
		Inspection: status.Inspection{Mode: "block", Active: true, Alerts: []status.Alert{{
			Timestamp: "2026-01-02T03:01:00.100000000Z",
			Signature: "</td><script>alert(1)</script>",
		}}},
	}
	checkView(t, s,
		`<main>`, `id="node">edge-1`, "HA · Up 1d 2m", `datetime="1970-01-01T00:01:00Z"`,
		"DNS over TLS", "a, b", `id="input"><data value="0">0</data>`, `id="forward">Unavailable`, "TCP 80",
		`data-label="Lease state">Leased`, `class="fixed">Static`, `datetime="1970-01-01T00:02:00Z"`,
		"&lt;b&gt;lab&lt;/b&gt;", "Block · Active", `datetime="2026-01-02T03:01:00.100000000Z"`,
		"&lt;/td&gt;&lt;script&gt;alert(1)&lt;/script&gt;",
	)
}

func TestViewAddresses(t *testing.T) {
	var s status.Snapshot
	if err := json.Unmarshal([]byte(`{
		"node":"edge-1","subnets":["192.0.2.0/25","198.51.100.128/27","10.77.0.0/16"],
		"paths":[{"gateway":"198.51.100.129"}],
		"dhcp":{"enabled":true,"reservations":[{"ip":"10.77.60.2"}],"leases":[{"ip":"192.0.2.45"}]},
		"dns":{"forwarders":["10.77.30.5 (local.example)","203.0.113.1 (remote.example)"]},
		"firewall":{"forwards":[{"destination":"10.77.20.8","destinationPort":443}]},
		"inspection":{"alerts":[{"source":"192.0.2.127","destination":"192.0.2.128"}]}
	}`), &s); err != nil {
		t.Fatal(err)
	}
	checkView(t, s,
		`data-label="Gateway">198.51.100.129/27<`,
		`data-label="IP address">10.77.60.2/16<`, `data-label="IP address">192.0.2.45/25<`,
		`10.77.30.5/16 (local.example), 203.0.113.1 (remote.example)`,
		`data-label="Destination">10.77.20.8/16 · port 443<`,
		`data-label="Source">192.0.2.127/25<`, `data-label="Destination">192.0.2.128<`,
	)
	if s.DHCP.Leases[0].IP != "192.0.2.45" || s.DNS.Forwarders[0] != "10.77.30.5 (local.example)" {
		t.Fatal("presentation must not change raw addresses")
	}
}

func TestViewMissingAndEmpty(t *testing.T) {
	checkView(t, status.Snapshot{}, `<main hidden>`, `id="node">Router status`, "No samples yet")
	s := status.Snapshot{
		Node:       "edge-1",
		DHCP:       status.DHCP{Enabled: true, Reservations: []status.Reservation{{Hostname: "lab"}}},
		Inspection: status.Inspection{Mode: "alert"},
	}
	checkView(t, s, "Leases unavailable", "Alerts unavailable", `data-label="Lease state">Unknown`)
	s.DHCP.Leases, s.Inspection.Alerts = []status.Lease{}, []status.Alert{}
	checkView(t, s, "No leases", "No recent alerts", `data-label="Lease state">No lease`)
	s.DHCP.Enabled, s.Inspection.Mode = false, "off"
	checkView(t, s, "DHCP is off", "Inspection is off")
}

func TestViewRoute(t *testing.T) {
	up, stable, failed := true, 3, 0
	s := status.Snapshot{
		Node: "edge-1", FailureRounds: 4, RecoverySeconds: 30,
		Paths: []status.Path{
			{Name: "fiber", Healthy: &up, StableSeconds: &stable, FailedRounds: &failed, SQM: &status.SQM{DownloadKbit: 15000}},
			{Name: "cell"},
		},
	}
	checkView(t, s, "WAN probes are stale", "No fresh probes", `data-label="CAKE" class="">Unknown`, "↓ 15 Mbit/s")
	s.WANFresh = true
	checkView(t, s, "No WAN selected", "Stable 3s")
	s.Preferred = &s.Paths[1].Name
	checkView(t, s, `id="selected" class="warn">cell`, "fiber recovering: 3s of 30s stable.")
	s.Preferred = &s.Paths[0].Name
	checkView(t, s, `id="selected" class="good">fiber`, "Highest priority")
	failed = 2
	checkView(t, s, "Degraded", "2 of 4 probe rounds failed.")
	up = false
	checkView(t, s, `class="bad">Down`, "Selected path has no confirmed healthy probe.")
}
