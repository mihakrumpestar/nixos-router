package web

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func linkNetwork() status.Snapshot {
	return status.Snapshot{
		Zones: map[string]status.Zone{"lan": {Subnet: "192.0.2.0/24"}},
		Devices: map[string]status.Device{
			"core": {Kind: "switch", Zone: "lan", IP: "192.0.2.2", Interval: 60, Management: "https"},
		},
		Reports: map[string]status.Report{
			"core": {Hostname: "edge", MAC: "02:00:00:00:00:02", Observed: 20},
		},
	}
}

func TestLinksDownstream(t *testing.T) {
	s := linkNetwork()
	const (
		middle = "02:00:00:00:00:03"
		edge   = "02:00:00:00:00:04"
		ap     = "02:00:00:00:00:05"
		phone  = "02:00:00:00:00:aa"
		desk   = "02:00:00:00:00:bb"
	)
	s.Devices["middle"] = status.Device{Kind: "switch", Zone: "lan", MAC: middle, Interval: 60}
	s.Devices["edge"] = status.Device{Kind: "switch", Zone: "lan", MAC: edge, Interval: 60}
	s.Devices["ap"] = status.Device{Kind: "access-point", Zone: "lan", MAC: ap, Interval: 60}
	s.DHCP.Leases = []status.Lease{{IP: "192.0.2.20", MAC: phone, Hostname: "phone"}}
	s.Reports["core"] = status.Report{Ports: []status.Port{
		{Name: "3", MACs: []string{middle, edge, ap, phone, desk}},
	}}
	s.Reports["middle"] = status.Report{Ports: []status.Port{
		{Name: "4", MACs: []string{edge, ap, phone, desk}},
	}}
	s.Reports["edge"] = status.Report{Ports: []status.Port{
		{Name: "5", PeerMAC: ap, MACs: []string{ap, phone}},
		{Name: "6", MACs: []string{desk, desk}},
	}}
	s.Reports["ap"] = status.Report{Clients: []status.Client{
		{MAC: strings.ToUpper(phone), Port: "5GHz", Hostname: "other"},
	}}
	m := newView(s).Topology
	lan := m.Networks[0]
	if m.Devices != 6 || len(lan.Children) != 1 || lan.Children[0].Count != 5 {
		t.Fatalf("missing or duplicate descendants: %+v", lan)
	}
	core := lan.Children[0]
	mid := core.Children[0]
	sw := mid.Children[0]
	if mid.MAC != middle || mid.Port != "3" || sw.MAC != edge || sw.Port != "4" || len(sw.Children) != 2 {
		t.Fatalf("wrong switch chain: %+v", core)
	}
	radio, wired := sw.Children[0], sw.Children[1]
	if radio.MAC != ap || radio.Port != "5" || radio.Count != 1 ||
		wired.MAC != desk || wired.Name != desk || wired.IP != "" || wired.Port != "6" ||
		!strings.Contains(wired.Detail, "Inferred") || wired.State == "Online" {
		t.Fatalf("wrong downstream port: %+v", sw)
	}
	if n := radio.Children[0]; n.Name != "phone" || n.Port != "5GHz" || n.State != "Leased" || n.MAC != phone {
		t.Fatalf("Wi-Fi association should override a learned link: %+v", n)
	}
	if s.Reports["ap"].Clients[0].MAC != strings.ToUpper(phone) {
		t.Fatal("snapshot mutated")
	}
}

func TestLinksReport(t *testing.T) {
	s := linkNetwork()
	s.Neighbors = []status.Neighbor{{Zone: "lan", IP: "192.0.2.2", MAC: "02:00:00:00:00:02"}}
	m := newView(s).Topology
	n := m.Networks[0].Children[0]
	if m.Devices != 1 || n.Name != "edge" || n.Report == nil || n.Report.Observed != 20 ||
		n.ManagementURL != "https://192.0.2.2" || n.MAC != "02:00:00:00:00:02" {
		t.Fatalf("report not merged: %+v", n)
	}

	r := s.Reports["core"]
	r.Stale = true
	r.Ports = []status.Port{{Name: "1", PeerMAC: "02:00:00:00:00:03"}}
	s.Reports["core"] = r
	d := s.Devices["core"]
	d.Label = "Configured name"
	s.Devices["core"] = d
	n = newView(s).Topology.Networks[0].Children[0]
	if n.Name != d.Label || n.Report == nil || !n.Report.Stale || n.State != "Stale" || n.Count != 0 {
		t.Fatalf("stale report: %+v", n)
	}
	delete(s.Reports, "core")
	n = newView(s).Topology.Networks[0].Children[0]
	if n.Report != nil || n.State != "Unavailable" {
		t.Fatalf("missing report: %+v", n)
	}

	s.Neighbors = nil
	for _, invalid := range []status.Device{
		{IP: "192.0.2.2/path", Management: "https"},
		{IP: "::1", Management: "https"},
		{IP: "192.0.2.2", Management: "file"},
		{IP: "192.0.2.2"},
		{Management: "http"},
	} {
		invalid.Zone, invalid.Interval = "lan", 30
		s.Devices["core"] = invalid
		s.Reports["core"] = status.Report{IP: "192.0.2.9"}
		if got := newView(s).Topology.Networks[0].Children[0].ManagementURL; got != "" {
			t.Errorf("unsafe management URL: %q", got)
		}
	}
}

func TestLinksUpstreamAndCycles(t *testing.T) {
	s := linkNetwork()
	const (
		router = "02:00:00:00:00:ff"
		core   = "02:00:00:00:00:02"
		edge   = "02:00:00:00:00:03"
		other  = "02:00:00:00:00:04"
	)
	s.LANMACs = map[string]string{"lan": strings.ToUpper(router)}
	s.Devices["edge"] = status.Device{Kind: "switch", Zone: "lan", MAC: edge, Interval: 60}
	down := false
	s.Reports["core"] = status.Report{MAC: core, Ports: []status.Port{
		{Name: "1", MACs: []string{router, other}},
		{Name: "2", Uplink: true, PeerMAC: other},
		{Name: "3", Up: &down, MACs: []string{other}},
		{Name: "4", PeerMAC: edge, MACs: []string{core, edge}},
	}}
	s.Reports["edge"] = status.Report{Ports: []status.Port{
		{Name: "1", PeerMAC: core},
	}}
	lan := newView(s).Topology.Networks[0]
	if lan.Count != 2 || len(lan.Children) != 2 {
		t.Fatalf("reciprocal reports must not create a cycle or choose a direction: %+v", lan)
	}
	s.Reports["edge"] = status.Report{Ports: []status.Port{
		{Name: "1", MACs: []string{core, other}},
	}}
	lan = newView(s).Topology.Networks[0]
	if lan.Count != 2 || len(lan.Children) != 1 || lan.Children[0].MAC != core || lan.Children[0].Children[0].Port != "4" {
		t.Fatalf("learned upstream traffic overrode a direct peer: %+v", lan)
	}
}

func TestLinksRoaming(t *testing.T) {
	s := linkNetwork()
	const phone = "02:00:00:00:00:aa"
	s.Devices["west"] = status.Device{Kind: "access-point", Zone: "lan", Interval: 60}
	s.Devices["east"] = s.Devices["west"]
	s.Reports["core"] = status.Report{Ports: []status.Port{{Name: "1", MACs: []string{phone}}}}
	r := status.Report{Clients: []status.Client{{MAC: phone, Port: "radio", Hostname: "phone"}}}
	s.Reports["east"], s.Reports["west"] = r, r
	lan := newView(s).Topology.Networks[0]
	if lan.Count != 4 || len(lan.Children) != 4 || lan.Children[3].MAC != phone || lan.Children[3].Port != "" {
		t.Fatalf("ambiguous association should stay on zone: %+v", lan)
	}
	r.Stale = true
	s.Reports["east"] = r
	lan = newView(s).Topology.Networks[0]
	west := lan.Children[2]
	if lan.Count != 4 || west.Name != "west" || west.Count != 1 || west.Children[0].Name != "phone" ||
		west.Children[0].MAC != phone || west.Children[0].IP != "" {
		t.Fatalf("didn't refresh direct association: %+v", lan)
	}
}

func TestLinksConflicts(t *testing.T) {
	s := linkNetwork()
	const (
		pinned = "02:00:00:00:00:61"
		guest  = "02:00:00:00:00:62"
		desk   = "02:00:00:00:00:63"
		phone  = "02:00:00:00:00:64"
	)
	s.Zones["wifi"] = status.Zone{Subnet: "198.51.100.0/24"}
	s.Devices["ap"] = status.Device{Kind: "access-point", Zone: "lan", Interval: 60}
	s.Devices["pinned"] = status.Device{Kind: "device", Zone: "lan", MAC: pinned, Parent: "ap", Port: "fixed"}
	s.Devices["desk"] = status.Device{Kind: "device", Zone: "lan", IP: "192.0.2.3", MAC: desk}
	s.Neighbors = []status.Neighbor{{Zone: "wifi", IP: "198.51.100.9", MAC: guest}}
	s.Reports["core"] = status.Report{Ports: []status.Port{
		{Name: "1", PeerMAC: pinned, MACs: []string{guest, phone}},
		{Name: "2", MACs: []string{phone}},
	}}
	s.Reports["ap"] = status.Report{Clients: []status.Client{
		{MAC: desk, IP: "192.0.2.4"}, // MAC matches but IP does not.
		{MAC: guest, IP: "198.51.100.9"},
	}}
	m := newView(s).Topology
	lan, wifi := m.Networks[0], m.Networks[1]
	if m.Devices != 6 || wifi.Count != 1 || wifi.Children[0].MAC != guest || len(lan.Children) != 4 {
		t.Fatalf("cross-zone or duplicate link: %+v", m.Networks)
	}
	ap := lan.Children[0]
	if ap.Count != 1 || ap.Children[0].MAC != pinned || ap.Children[0].Port != "fixed" ||
		lan.Children[1].Count != 0 || lan.Children[2].MAC != phone || lan.Children[3].IP != "192.0.2.3" {
		t.Fatalf("ambiguous data displaced manual inventory: %+v", lan)
	}
}

func TestLinksReportIdentity(t *testing.T) {
	s := linkNetwork()
	d := s.Devices["core"]
	d.MAC = "02:00:00:00:00:02"
	s.Devices["core"] = d
	for _, report := range []status.Report{
		{MAC: "02:00:00:00:00:03"}, {IP: "192.0.2.4"},
	} {
		report.Hostname = "wrong"
		report.Clients = []status.Client{{MAC: "02:00:00:00:00:05"}}
		s.Reports["core"] = report
		n := newView(s).Topology.Networks[0].Children[0]
		if n.Count != 0 || n.Name != "core" || n.MAC != d.MAC || n.IP != d.IP || n.State != "Unavailable" {
			t.Fatalf("accepted conflicting report: %+v", n)
		}
	}
	d.Interval = 0
	s.Devices["core"] = d
	s.Reports["core"] = status.Report{Hostname: "disabled"}
	if n := newView(s).Topology.Networks[0].Children[0]; n.Report != nil || n.Name != "core" || n.State != "Configured" {
		t.Fatalf("disabled poll changed inventory: %+v", n)
	}
}

func TestLinksClientIdentity(t *testing.T) {
	s := linkNetwork()
	const client = "02:00:00:00:00:aa"
	s.Devices["desk"] = status.Device{Kind: "device", IP: "192.0.2.3", Zone: "lan"}
	s.Reports["core"] = status.Report{Clients: []status.Client{{IP: "192.0.2.3", MAC: client}}}
	lan := newView(s).Topology.Networks[0]
	if lan.Count != 2 || len(lan.Children) != 1 || lan.Children[0].Children[0].Name != "desk" ||
		lan.Children[0].Children[0].MAC != client {
		t.Fatalf("direct observation duplicated an IP-only node: %+v", lan)
	}
}

func TestLinksInvalidBranch(t *testing.T) {
	s := linkNetwork()
	s.Devices["first"] = status.Device{Kind: "switch", Zone: "lan", Parent: "second"}
	s.Devices["second"] = status.Device{Kind: "switch", Zone: "lan", Parent: "first"}
	lan := newView(s).Topology.Networks[0]
	if lan.Count != 3 || len(lan.Children) != 3 {
		t.Fatalf("malformed inventory hid a branch: %+v", lan)
	}
}

func TestLinksUnrelatedSwitches(t *testing.T) {
	s := linkNetwork()
	const mac = "02:00:00:00:00:aa"
	s.Devices["peer"] = status.Device{Kind: "switch", Zone: "lan", Interval: 60}
	s.Neighbors = []status.Neighbor{{Zone: "lan", IP: "192.0.2.9", MAC: mac}}
	s.Reports["peer"] = status.Report{Ports: []status.Port{{Name: "1", MACs: []string{mac}}}}
	s.Reports["core"] = status.Report{Ports: []status.Port{{Name: "2", MACs: []string{mac}}}}
	lan := newView(s).Topology.Networks[0]
	if lan.Count != 3 || len(lan.Children) != 3 || lan.Children[2].MAC != mac || lan.Children[2].Port != "" {
		t.Fatalf("unrelated switches cannot determine a unique port: %+v", lan)
	}
}

func TestLinksDiscoveryLimit(t *testing.T) {
	s := linkNetwork()
	const (
		edge     = "fe:00:00:00:00:01"
		desk     = "fe:00:00:00:00:02"
		lease    = "fe:00:00:00:00:03"
		neighbor = "fe:00:00:00:00:04"
		peer     = "fe:00:00:00:00:05"
		phone    = "fe:00:00:00:00:06"
	)
	s.Devices["edge"] = status.Device{Kind: "switch", Zone: "lan", MAC: edge, Interval: 60}
	s.Devices["desk"] = status.Device{Kind: "device", Zone: "lan", MAC: desk}
	s.DHCP.Leases = []status.Lease{{IP: "192.0.2.3", MAC: lease}}
	s.Neighbors = []status.Neighbor{{Zone: "lan", IP: "192.0.2.4", MAC: neighbor}}
	macs := []string{edge, desk, lease, neighbor, peer, phone}
	for i := range 4090 {
		macs = append(macs, fmt.Sprintf("02:01:00:00:%02x:%02x", i/256, i%256))
	}
	s.Reports["core"] = status.Report{Ports: []status.Port{{Name: "1", MACs: macs}}}
	s.Reports["edge"] = status.Report{
		Ports:   []status.Port{{Name: "2", MACs: []string{desk, lease, neighbor}, PeerMAC: peer}},
		Clients: []status.Client{{MAC: phone, Port: "radio"}},
	}
	m := newView(s).Topology
	if !m.DiscoveryLimited || m.Devices != 1024+5 || len(m.Networks[0].Children) != 1 {
		t.Fatalf("overflow: limited=%v devices=%d", m.DiscoveryLimited, m.Devices)
	}
	core := m.Networks[0].Children[0]
	if len(core.Children) != 1023 || core.Children[0].MAC != edge || core.Children[0].Count != 5 {
		t.Fatalf("missing inferred branches or direct clients: %d children", len(core.Children))
	}
	for _, mac := range []string{desk, lease, neighbor, peer, phone} {
		if !slices.ContainsFunc(core.Children[0].Children, func(n mapNode) bool { return n.MAC == mac }) {
			t.Errorf("missing %s downstream", mac)
		}
	}
	slices.Reverse(macs)
	if !reflect.DeepEqual(newView(s).Topology, m) {
		t.Error("selected nodes changed when the forwarding table order changed")
	}
	slices.Reverse(macs)
	s.Reports["core"].Ports[0].MACs = macs[:6+1022]
	if exact := newView(s).Topology; exact.DiscoveryLimited || exact.Devices != m.Devices {
		t.Errorf("exact limit: limited=%v devices=%d", exact.DiscoveryLimited, exact.Devices)
	}
}
