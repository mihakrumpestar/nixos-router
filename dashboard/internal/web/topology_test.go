package web

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func sampleNetwork(t *testing.T) status.Snapshot {
	t.Helper()
	var s status.Snapshot
	err := json.Unmarshal([]byte(`{
		"node":"edge","mode":"standalone","timestamp":30,
		"subnets":["192.0.2.0/24","198.51.100.0/24","10.77.1.0/24","10.77.2.0/24"],
		"preferred":"fiber","wanFresh":true,
		"paths":[
			{"name":"fiber","interface":"wan0","gateway":"192.0.2.1","healthy":true},
			{"name":"lte","interface":"wan0","gateway":"198.51.100.1","healthy":false}
		],
		"zones":{
			"lan":{"interface":"lan0","subnet":"10.77.1.0/24","management":true,"vip":"10.77.1.1",
				"addresses":{"edge":"10.77.1.2","peer":"10.77.1.3"}},
			"iot":{"interface":"iot0","subnet":"10.77.2.0/24","vlan":42,"vip":"10.77.2.1"}
		},
		"devices":{
			"core":{"kind":"switch","zone":"lan","label":"Core","ip":"10.77.1.4"},
			"office":{"kind":"access-point","zone":"lan","parent":"core","port":"8"},
			"printer":{"kind":"device","zone":"lan","parent":"office","mac":"02:00:00:00:00:aa"}
		},
		"dhcp":{"enabled":true,
			"reservations":[
				{"zone":"lan","hostname":"print","ip":"10.77.1.5","mac":"02:00:00:00:00:aa"},
				{"zone":"lan","hostname":"desk","ip":"10.77.1.6","mac":"02:00:00:00:00:bb"}
			],
			"leases":[
				{"hostname":"print","ip":"10.77.1.5","mac":"02:00:00:00:00:AA","expires":300},
				{"hostname":"other","ip":"10.77.1.6","mac":"02:00:00:00:00:cc","expires":300},
				{"hostname":"bulb","ip":"10.77.2.6","mac":"02:00:00:00:00:aa","expires":300}
			]},
		"neighbors":[
			{"zone":"lan","ip":"10.77.1.4","mac":"02:00:00:00:00:01"},
			{"zone":"lan","ip":"10.77.1.5","mac":"02:00:00:00:00:aa"},
			{"zone":"iot","ip":"10.77.2.12","mac":"02:00:00:00:00:12"}
		],
		"firewall":{"forwards":[{"zone":"lan","destination":"10.77.1.4"},{"zone":"lan","destination":"10.77.1.9"}]}
	}`), &s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTopology(t *testing.T) {
	s := sampleNetwork(t)
	m := newView(s).Topology
	if m.Router.IP != "10.77.1.2/24" || m.Router.Name != "edge" || m.Devices != 8 || m.Switches != 1 || !m.LeasesAvailable {
		t.Fatalf("unexpected summary: %+v", m)
	}
	if len(m.Networks) != 2 || m.Networks[0].Count != 2 || m.Networks[1].Count != 6 {
		t.Fatalf("wrong network groups: %+v", m.Networks)
	}
	iot, lan := m.Networks[0], m.Networks[1]
	if !strings.Contains(iot.Detail, "VLAN 42") || iot.IP != "10.77.2.1/24" || len(iot.Children) != 2 {
		t.Fatalf("missing tagged network: %+v", iot)
	}
	core := lan.Children[0]
	if core.Name != "Core" || core.MAC != "02:00:00:00:00:01" || core.Count != 2 || len(core.Children) != 1 {
		t.Fatalf("bad switch: %+v", core)
	}
	ap := core.Children[0]
	if ap.Kind != "access-point" || ap.Port != "8" || len(ap.Children) != 1 {
		t.Fatalf("bad attachment: %+v", ap)
	}
	printer := ap.Children[0]
	if printer.IP != "10.77.1.5/24" || printer.Name != "printer" || printer.State != "Leased" {
		t.Fatalf("inventory, reservation, lease and neighbor should be one node: %+v", printer)
	}
	if len(lan.Children) != 4 || lan.Children[1].State != "Forward target" ||
		lan.Children[2].State != "Reserved" || lan.Children[3].State != "Leased" ||
		lan.Children[2].ID == lan.Children[3].ID {
		t.Fatalf("mismatched MAC should not take over a reservation: %+v", lan.Children)
	}
	slices.Reverse(s.DHCP.Leases)
	slices.Reverse(s.Neighbors)
	if !reflect.DeepEqual(newView(s).Topology, m) {
		t.Error("device order changed between equivalent updates")
	}
}

func TestTopologyFailover(t *testing.T) {
	s := sampleNetwork(t)
	m := newView(s).Topology
	if len(m.Gateways) != 2 || m.Gateways[0].State != "Selected" || m.Gateways[1].State != "Down" {
		t.Fatalf("gateways on shared interface: %+v", m.Gateways)
	}
	s.Mode = "ha"
	s.Preferred = &s.Paths[1].Name
	s.Paths[0].Healthy, s.Paths[1].Healthy = s.Paths[1].Healthy, s.Paths[0].Healthy
	m = newView(s).Topology
	if m.Gateways[0].State != "Down" || m.Gateways[1].State != "Selected" || m.Devices != 9 {
		t.Fatalf("missing peer or incorrect path: %+v", m)
	}
	s.WANFresh = false
	for _, n := range newView(s).Topology.Gateways {
		if n.State != "Unknown" {
			t.Errorf("stale gateway: %+v", n)
		}
	}
}

func TestTopologyMissingObservations(t *testing.T) {
	s := sampleNetwork(t)
	s.DHCP.Leases, s.Neighbors, s.Devices, s.Firewall.Forwards = nil, nil, nil, nil
	m := newView(s).Topology
	if m.LeasesAvailable || m.Devices != 2 || m.Switches != 0 || m.Networks[1].Children[0].State != "Reserved" {
		t.Fatalf("must show reservations without inferring placement or activity: %+v", m)
	}
	s.Zones = nil
	m = newView(s).Topology
	if len(m.Networks) != 1 || m.Networks[0].Name != "Unassigned" || m.Devices != 2 {
		t.Fatalf("legacy snapshot lost devices: %+v", m)
	}
}

func TestTopologyInventoryIdentity(t *testing.T) {
	s := sampleNetwork(t)
	s.Devices["desk"] = status.Device{
		Zone: "lan", Kind: "device", Parent: "core",
		IP: "10.77.1.6", MAC: "02:00:00:00:00:bb", Port: "6",
	}
	m := newView(s).Topology
	lan := m.Networks[1]
	if m.Devices != 8 || len(lan.Children) != 3 {
		t.Fatalf("unexpected duplicates: %+v", lan)
	}
	core := lan.Children[0]
	if len(core.Children) != 2 || core.Children[1].Name != "desk" || core.Children[1].State != "Reserved" {
		t.Fatalf("reservation should remain on the configured port: %+v", core.Children)
	}
	if other := lan.Children[2]; other.Name != "other" || other.Port != "" || other.State != "Leased" {
		t.Fatalf("conflicting lease inherited another client's port: %+v", other)
	}
}

func TestTopologyIndexesResolvedBranches(t *testing.T) {
	s := sampleNetwork(t)
	core := s.Devices["core"]
	core.Interval = 60
	s.Devices["core"] = core
	s.Reports = map[string]status.Report{
		"core": {Ports: []status.Port{
			{Name: "1", Up: new(true), MACs: []string{"02:00:00:00:00:cc", "02:00:00:00:00:aa"}},
			{Name: "2", Up: new(false)},
			{Name: "3"},
		}},
	}
	m := newView(s).Topology
	if len(m.Infrastructure) != 2 || len(m.Clients) != 6 || m.Devices != m.Router.Count {
		t.Fatal("inventory and client lists must partition the map")
	}
	sw, ap := m.Infrastructure[0], m.Infrastructure[1]
	if sw != &m.Networks[1].Children[0] || sw.KnownPorts != 2 || sw.UpPorts != 1 {
		t.Fatal("switch list must reference the map node and exclude unknown link states")
	}
	if ap.ParentID != sw.ID || ap.Parent != sw.Name || ap.Evidence != "Declared" || ap.Path != "edge / lan / Core / office" {
		t.Fatalf("declared uplink: %+v", ap)
	}
	byName := make(map[string]*mapNode)
	for _, n := range m.Clients {
		byName[n.Name] = n
	}
	if n := byName["printer"]; n == nil || n.ParentID != ap.ID || n.Path != ap.Path+" / printer" {
		t.Fatal("missing nested client or wrong path")
	}
	if n := byName["other"]; n == nil || n.ParentID != sw.ID || n.Port != "1" || n.Evidence != "Learned" {
		t.Fatal("missing learned attachment")
	}
	if ports := sw.Attachments; len(ports["1"]) != 1 || ports["1"][0] != byName["other"] ||
		len(ports["8"]) != 1 || ports["8"][0] != ap {
		t.Fatal("a downstream MAC must not also appear as a mapped client of the upstream switch")
	}
	if n := byName["desk"]; n == nil || n.Parent != "lan" || n.Evidence != "Logical" || n.Port != "" {
		t.Fatal("conflicting reservation must stay in the logical network")
	}
}

func TestTopologyIndexTracksRoaming(t *testing.T) {
	s := linkNetwork()
	s.Node = "edge"
	const mac = "02:00:00:00:00:99"
	s.Devices["office"] = status.Device{Kind: "access-point", Zone: "lan", Interval: 60}
	s.DHCP.Leases = []status.Lease{{IP: "192.0.2.10", MAC: mac, Hostname: "phone"}}
	s.Reports["office"] = status.Report{Clients: []status.Client{{MAC: mac, Port: "Radio 2"}}}
	before := newView(s).Topology.Clients
	if len(before) != 1 || before[0].Evidence != "Wi-Fi association" || before[0].Parent != "office" {
		t.Fatal("wireless station not indexed")
	}
	s.Reports["office"] = status.Report{Stale: true, Clients: s.Reports["office"].Clients}
	s.Reports["core"] = status.Report{Ports: []status.Port{{Name: "4", PeerMAC: mac}}}
	after := newView(s).Topology.Clients
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].Path != "edge / lan / core / phone" ||
		after[0].Evidence != "Direct peer" || after[0].Port != "4" {
		t.Fatal("stale association leaked into the updated client path or changed its identity")
	}
}

func TestTopologyPageAndStream(t *testing.T) {
	s := sampleNetwork(t)
	idle, memory := 0, 41
	s.System = status.System{CPU: &idle, Memory: &memory, Load: "0.12"}
	s.Devices["office"] = status.Device{
		Zone: "lan", Kind: "access-point", Parent: "core",
		Label: "Office <east>", Port: "8",
	}
	checkView(t, s,
		`id="topology"`, `id="map-node-gateway-fiber"`, `id="map-node-inventory-office"`,
		`Office &lt;east&gt;`, `Port 8`, `10.77.1.5/24`, `02:00:00:00:00:aa`,
		`stroke-dasharray="0 100"`, `41%`, `0.12`,
	)
}

func TestConsoleLinks(t *testing.T) {
	s := sampleNetwork(t)
	core := s.Devices["core"]
	core.Interval = 60
	s.Devices["core"] = core
	s.Reports = map[string]status.Report{
		"core": {Model: "Lab switch", CPU: new(0), Ports: []status.Port{
			{Name: "8", Label: "Office", Up: new(true)},
		}},
	}
	v := newView(s)
	body, err := v.render("dashboard", windows[0])
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	for _, section := range []string{"overview", "topology", "devices", "clients", "services", "security"} {
		if !strings.Contains(html, `href="#`+section+`"`) || strings.Count(html, `id="`+section+`"`) != 1 {
			t.Errorf("missing navigation or ambiguous destination for %s", section)
		}
	}
	for _, list := range [][]*mapNode{v.Topology.Infrastructure, v.Topology.Clients} {
		for _, n := range list {
			if strings.Count(html, `id="map-node-`+n.ID+`"`) != 1 ||
				strings.Count(html, `id="locate-`+n.ID+`"`) != 1 ||
				!strings.Contains(html, `href="#map-node-`+n.ID+`"`) {
				t.Errorf("directory entry %q does not link to a unique map node", n.ID)
			}
		}
	}
	checkView(t, s, `edge / lan / Core / office / printer`, `Lab switch`, `id="port-inventory-core-0"`, `id="endpoints"`, `id="inventory"`)
}
