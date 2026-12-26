package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestMapPortPath(t *testing.T) {
	s := linkNetwork()
	const router, edge, phone = "02:00:00:00:00:01", "02:00:00:00:00:04", "02:00:00:00:00:05"
	s.LANMACs = map[string]string{"lan": router}
	s.Devices["ap"] = status.Device{Kind: "access-point", Zone: "lan", MAC: edge, Interval: 60}
	s.Reports["core"] = status.Report{Ports: []status.Port{
		{Name: "3", Up: new(true), SpeedMbps: 10000, MACs: []string{router}},
		{Name: "6", Up: new(true), SpeedMbps: 2500, MACs: []string{edge, phone}},
		{Name: "8", Up: new(false), SpeedMbps: 1000},
	}}
	s.Reports["ap"] = status.Report{
		Rates: map[string]status.PortRate{
			"1":       {RX: new(2.5e6), TX: new(3e3), Seconds: 120},
			"Radio 2": {RX: new(1e6), TX: new(2e6), Seconds: 120},
		},
		Ports: []status.Port{
			{Name: "1", Up: new(true), SpeedMbps: 2500, Uplink: true},
			{Name: "Radio 2", SpeedMbps: 5400},
		},
		Clients: []status.Client{{MAC: phone, Port: "Radio 2", Hostname: "phone"}},
	}
	m := newView(s).Topology
	sw, ap, client := m.Infrastructure[0], m.Infrastructure[1], m.Clients[0]
	if l := sw.Link; l == nil || l.From != "" || l.To != "3" || l.Speed != "10 Gbps" || l.State != "Up" {
		t.Fatalf("router-facing port: %+v", l)
	}
	if l := ap.Link; l == nil || l.From != "6" || l.To != "1" || l.Speed != "2.5 Gbps" ||
		l.FromID != "port-inventory-core-1" || l.ToID != "port-inventory-ap-0" || l.State != "Up" {
		t.Fatalf("two-ended switch to AP link: %+v", l)
	}
	if l := client.Link; l == nil || !l.Wireless || l.From != "Radio 2" || l.State != "Associated" || l.Speed != "" || l.Rate != nil {
		t.Fatalf("radio capacity is not a station speed: %+v", l)
	}
	if r := ap.Link.Rate; r == nil || r.Down != "2.5 Mbit/s" || r.Up != "3 kbit/s" || r.Window != "120s avg" {
		t.Fatalf("device-side uplink directions: %+v", r)
	}
	if len(ap.PortTiles) != 2 || ap.PortTiles[1].ID != client.Link.FromID || ap.PortTiles[1].Label != "R2" {
		t.Fatalf("missing radio anchor: %+v", ap.PortTiles)
	}
	if len(sw.PortTiles) != 3 || sw.PortTiles[1].ID != ap.Link.FromID ||
		!strings.Contains(sw.PortTiles[1].Title, ap.Name) || strings.Contains(sw.PortTiles[1].Title, "phone") ||
		sw.PortTiles[2].State != "Down" || strings.Contains(sw.PortTiles[2].Title, "Gbps") {
		t.Fatalf("incorrect port strip: %+v", sw.PortTiles)
	}
	checkView(t, s, `id="map-wires"`, `id="tile-port-inventory-ap-0"`, `id="tile-port-inventory-ap-1"`,
		`↓ 2.5 Mbit/s`, `↑ 3 kbit/s`, `120s avg`, `class="link-speed">2.5 Gbps`,
		`class="link-state good">Associated`, `id="tile-port-inventory-core-2"`,
		`class="link-parent" href="#port-inventory-core-1"`, `class="link-local" href="#port-inventory-ap-0"`)
	html, err := newView(s).render("dashboard", windows[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, duplicate := range []string{`class="uplink-pin"`, `id="pin-port-`, `P6 → P1`, `Uplink P3`} {
		if strings.Contains(string(html), duplicate) {
			t.Errorf("duplicate port annotation %q", duplicate)
		}
	}
}

func TestRouterLinkRates(t *testing.T) {
	s := sampleNetwork(t)
	s.Paths[0].Download, s.Paths[0].Upload = "10 Mbit/s", "Counter reset"
	s.Paths[1].Download, s.Paths[1].Upload = "Sampling…", "Unavailable"
	s.LANRates = map[string]status.PortRate{"lan": {RX: new(0.0), TX: new(1500.0), Seconds: 1.03}}
	m := newView(s).Topology
	if m.Gateways[1].Link != nil || m.Networks[0].Link != nil || m.Infrastructure[0].Link != nil {
		t.Fatal("missing counters or individual switch attributed a rate")
	}
	if r := m.Gateways[0].Link.Rate; r.Window != "Live" || r.Down != "10 Mbit/s" || r.Up != "" {
		t.Fatalf("bad forwarded WAN rate: %+v", r)
	}
	if r := m.Networks[1].Link.Rate; r.Window != "Live" || r.Down != "1.5 kbit/s" || r.Up != "0 bit/s" {
		t.Fatalf("LAN TX must point down and RX up: %+v", r)
	}
	checkView(t, s, `↓ 10 Mbit/s`, `↓ 1.5 kbit/s`, `↑ 0 bit/s`, `class="link-window">Live`)
}

func TestParentPortRate(t *testing.T) {
	s := linkNetwork()
	s.Devices["printer"] = status.Device{Kind: "device", Zone: "lan", Parent: "core", Port: "16"}
	r := status.Report{Rates: map[string]status.PortRate{"16": {RX: new(408.0), TX: new(5e6), Seconds: 63}}}
	for i := 1; i <= 16; i++ {
		r.Ports = append(r.Ports, status.Port{Name: fmt.Sprint(i), Up: new(true)})
	}
	s.Reports["core"] = r
	m := newView(s).Topology
	if rate := m.Clients[0].Link.Rate; rate == nil || rate.Down != "5 Mbit/s" || rate.Up != "408 bit/s" || rate.Window != "63s avg" {
		t.Fatalf("parent TX must point down and RX up: %+v", rate)
	}
	if sw := m.Infrastructure[0]; sw.MorePorts != 3 || len(sw.PortTiles) != 13 || sw.PortTiles[12].ID != m.Clients[0].Link.FromID {
		t.Fatal("connected ports beyond the preview limit need an anchor")
	}
	s.Devices["desk"] = s.Devices["printer"]
	for _, client := range newView(s).Topology.Clients {
		if client.Link.Rate != nil {
			t.Fatal("assigned a shared port's rate to a client")
		}
	}
	delete(s.Devices, "desk")
	r.Stale = true
	s.Reports["core"] = r
	if newView(s).Topology.Clients[0].Link.Rate != nil {
		t.Fatal("showing an obsolete port rate")
	}
}

func TestMapDeclaredPortStates(t *testing.T) {
	s := linkNetwork()
	s.Devices["desk"] = status.Device{Kind: "device", Zone: "lan", Parent: "core", Port: "4"}
	for _, tt := range []struct {
		up           *bool
		stale        bool
		state, speed string
	}{
		{new(true), false, "Up", "100 Mbps"},
		{new(false), false, "Down", ""},
		{nil, false, "Unknown", "100 Mbps"},
		{new(true), true, "Stale", ""},
	} {
		s.Reports["core"] = status.Report{Stale: tt.stale, Ports: []status.Port{{Name: "4", Up: tt.up, SpeedMbps: 100}}}
		m := newView(s).Topology
		if l := m.Clients[0].Link; l == nil || l.State != tt.state || l.Speed != tt.speed || l.From != "4" {
			t.Errorf("expected %s %s, got %+v", tt.state, tt.speed, l)
		}
		if got := m.Infrastructure[0].PortTiles[0].State; got != tt.state {
			t.Errorf("tile shows %s, want %s", got, tt.state)
		}
	}
	delete(s.Reports, "core")
	if l := newView(s).Topology.Clients[0].Link; l == nil || l.State != "Unknown" || l.FromID != "" || l.Speed != "" {
		t.Fatalf("missing report must not imply a failed port or a link to a missing tile: %+v", l)
	}
}

func TestMapPortAmbiguity(t *testing.T) {
	parent := mapNode{Kind: "switch", Report: &status.Report{Ports: []status.Port{{Name: "5", Up: new(true), SpeedMbps: 1000}}}}
	n := mapNode{Kind: "switch", Port: "5", Report: &status.Report{}}
	for _, p := range []status.Port{
		{Name: "6", Uplink: true, Up: new(false)},
		{Name: "6", Uplink: true, Up: new(true), SpeedMbps: 10000},
	} {
		n.Report.Ports = []status.Port{p}
		if l := incomingLink(&parent, &n, ""); l.State != "Conflict" || l.Speed != "" {
			t.Errorf("disagreement hidden: %+v", l)
		}
	}
	n.Report.Ports = nil
	for i := 1; i <= 24; i++ {
		n.Report.Ports = append(n.Report.Ports, status.Port{Name: fmt.Sprint(i), Uplink: i > 22})
	}
	if l := incomingLink(&parent, &n, ""); l.To != "" || l.Speed != "1 Gbps" || l.State != "Up" {
		t.Errorf("ambiguous device-side port should not hide known parent port: %+v", l)
	}
	n.indexPortTiles()
	if len(n.PortTiles) != 12 || n.MorePorts != 12 {
		t.Fatal("large port strip not bounded")
	}
}

func TestMapLocalUplink(t *testing.T) {
	const router = "02:00:00:00:00:01"
	sw := mapNode{Kind: "switch", Report: &status.Report{Ports: []status.Port{
		{Name: "sfp1", Up: new(true), MACs: []string{router}},
		{Name: "sfp2", Up: new(false), MACs: []string{router}},
	}}}
	zone := mapNode{Kind: "zone"}
	if l := incomingLink(&zone, &sw, router); l == nil || l.To != "sfp1" || l.Speed != "" || l.State != "Up" {
		t.Fatalf("named uplink with no speed: %+v", l)
	}
	sw.Report.Stale = true
	if incomingLink(&zone, &sw, router) != nil {
		t.Fatal("stale forwarding table must not identify an uplink")
	}
}

func TestMapUplinkBeyondTileLimit(t *testing.T) {
	sw := mapNode{ID: "edge", Kind: "switch", Report: &status.Report{}}
	for i := 1; i <= 24; i++ {
		sw.Report.Ports = append(sw.Report.Ports, status.Port{Name: fmt.Sprint(i), Uplink: i == 24})
	}
	sw.Link = incomingLink(&mapNode{Kind: "zone"}, &sw, "")
	sw.indexPortTiles()
	if len(sw.PortTiles) != 13 || sw.MorePorts != 11 || sw.PortTiles[12].ID != sw.Link.ToID || sw.PortTiles[12].Name != "24" {
		t.Fatalf("the incoming wire needs the real uplink tile: %+v", sw.PortTiles)
	}
}
