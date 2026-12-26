package web

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

type topology struct {
	Gateways         []mapNode
	Router           mapNode
	Networks         []mapNode
	Infrastructure   []*mapNode
	Clients          []*mapNode
	Devices          int
	Switches         int
	LeasesAvailable  bool
	DiscoveryLimited bool
}

type mapNode struct {
	ID, Kind, Name string
	IP, MAC, Port  string
	Detail, State  string
	Tone           string
	Children       []mapNode
	Count          int
	Report         *status.Report
	ManagementURL  string
	Path, Parent   string
	ParentID       string
	Evidence       string
	UpPorts        int
	KnownPorts     int
	Attachments    map[string][]*mapNode
	Link           *mapLink
	PortTiles      []mapPortTile
	MorePorts      int
}

func (v *dashboardView) topology() topology {
	t := topology{
		Router:          mapNode{ID: "router", Name: v.Node, Kind: "router", State: "Local", Path: v.Node},
		LeasesAvailable: v.DHCP.Leases != nil,
	}
	for _, path := range v.Paths {
		b := health(path, v.WANFresh)
		n := mapNode{
			ID: "gateway-" + path.Name, Kind: "gateway", Name: path.Name,
			IP: v.Address(path.Gateway), Detail: path.Interface, State: b.Label, Tone: b.Tone,
			Path: path.Name, Evidence: "Configured",
			Link: liveLink(path.Name+" · forwarded traffic on "+path.Interface, path.Download, path.Upload),
		}
		if v.WANFresh && v.Preferred != nil && path.Name == *v.Preferred {
			n.State = "Selected"
			if b.Label != "Healthy" {
				n.Detail += " · " + b.Label
			}
		}
		t.Gateways = append(t.Gateways, n)
	}

	// Prefixes are disjoint. Never infer a physical link from a subnet.
	zones := slices.Sorted(maps.Keys(v.Zones))
	prefixes := make(map[string]netip.Prefix, len(zones))
	for _, name := range zones {
		z := v.Zones[name]
		prefixes[name], _ = netip.ParsePrefix(z.Subnet)
		if z.Management {
			t.Router.IP = v.Address(z.Addresses[v.Node])
			t.Router.Detail = z.Interface
		}
	}
	zoneFor := func(ip string) string {
		addr, err := netip.ParseAddr(ip)
		if err == nil {
			for _, name := range zones {
				if prefixes[name].Contains(addr) {
					return name
				}
			}
		}
		return ""
	}

	inv := newInventory(v.Snapshot, zoneFor)
	for _, r := range v.DHCP.Reservations {
		zone := r.Zone
		if _, ok := v.Zones[zone]; !ok {
			zone = zoneFor(r.IP)
		}
		inv.observe(zone, r.IP, r.MAC, r.Hostname, "Reserved")
	}
	for _, l := range v.DHCP.Leases {
		inv.observe(zoneFor(l.IP), l.IP, l.MAC, l.Hostname, "Leased")
	}
	for _, n := range v.Neighbors {
		inv.observe(n.Zone, n.IP, n.MAC, "", "Neighbor")
	}
	for _, f := range v.Firewall.Forwards {
		if !inv.knownIP[f.Destination] && v.Zones[f.Zone].Subnet != "" {
			inv.observe(f.Zone, f.Destination, "", "", "Forward target")
		}
	}
	t.DiscoveryLimited = inv.links(v.Snapshot, zoneFor)
	for _, name := range zones {
		z := v.Zones[name]
		n := mapNode{
			ID: "zone-" + name, Kind: "zone", Name: name, IP: v.Address(z.VIP), Detail: z.Interface,
		}
		if z.VLAN != nil {
			n.Detail += fmt.Sprintf(" · VLAN %d", *z.VLAN)
		}
		if z.Management {
			n.State = "Management"
			// A management address alone says nothing about peer health.
			if v.Mode == "ha" {
				for _, peer := range slices.Sorted(maps.Keys(z.Addresses)) {
					if peer != v.Node {
						inv.attach(name, "", &mapNode{
							ID: "peer-" + peer, Kind: "router", Name: peer,
							IP: v.Address(z.Addresses[peer]), State: "Configured", Detail: "HA peer",
						})
					}
				}
			}
		}
		inv.populate(&n, name, "", v.Address)
		t.Networks = append(t.Networks, n)
	}
	// Keep leases visible across a subnet change or an older snapshot.
	if len(inv.children[attachment{}]) > 0 {
		n := mapNode{ID: "unassigned", Kind: "zone", Name: "Unassigned", Detail: "No matching subnet"}
		inv.populate(&n, "", "", v.Address)
		t.Networks = append(t.Networks, n)
	}
	for i := range t.Networks {
		n := &t.Networks[i]
		t.indexBranch(&t.Router, n, v.LANMACs[n.Name])
		if rate := measuredRate(v.LANRates[n.Name], true, n.Detail+" · router interface traffic"); rate != nil {
			rate.Window = "Live"
			n.Link = &mapLink{Title: rate.Title, Rate: rate}
		}
	}
	t.Devices = len(t.Infrastructure) + len(t.Clients)
	t.Router.Count = t.Devices
	return t
}

// Index the resolved, sorted tree, not the raw inventory. The inspector and
// both lists then share the map's identity, placement and conflict decisions.
func (t *topology) indexBranch(parent, n *mapNode, routerMAC string) {
	n.Parent, n.ParentID = parent.Name, parent.ID
	n.Path = n.Name
	if parent.Path != "" {
		n.Path = parent.Path + " / " + n.Name
	}
	if n.Evidence == "" {
		n.Evidence = "Logical"
	}
	n.Link = incomingLink(parent, n, routerMAC)
	if n.Report != nil {
		for _, p := range n.Report.Ports {
			if p.Up != nil {
				n.KnownPorts++
				if *p.Up {
					n.UpPorts++
				}
			}
		}
	}
	switch n.Kind {
	case "zone":
		// Network groups are navigation landmarks, not devices.
	case "switch", "access-point", "router":
		t.Infrastructure = append(t.Infrastructure, n)
		if n.Kind == "switch" {
			t.Switches++
		}
	default:
		t.Clients = append(t.Clients, n)
	}
	for i := range n.Children {
		child := &n.Children[i]
		t.indexBranch(n, child, routerMAC)
		// Learned MACs can be several hops away. Offer navigation only
		// to nodes whose resolved attachment is this port on this device.
		if n.Report != nil && child.Port != "" {
			if n.Attachments == nil {
				n.Attachments = make(map[string][]*mapNode)
			}
			n.Attachments[child.Port] = append(n.Attachments[child.Port], child)
		}
	}
	n.indexPortTiles()
}

type attachment struct{ zone, parent string }
type identity struct{ zone, ip, mac string }

var idSeparators = strings.NewReplacer(".", "-", ":", "-")

type inventory struct {
	children map[attachment][]*mapNode
	index    map[identity]*mapNode
	knownIP  map[string]bool
	declared map[string]*mapNode
	parents  branches
}

func newInventory(s status.Snapshot, zoneFor func(string) string) *inventory {
	inv := &inventory{
		children: make(map[attachment][]*mapNode),
		index:    make(map[identity]*mapNode),
		knownIP:  make(map[string]bool),
		declared: make(map[string]*mapNode),
		parents:  make(branches),
	}
	configured := make(branches)
	for id, d := range s.Devices {
		if parent, ok := s.Devices[d.Parent]; ok && parent.Zone == d.Zone && parent.Kind != "device" {
			configured[id] = d.Parent
		}
	}
	for id, d := range s.Devices {
		name := d.Label
		if name == "" {
			name = id
		}
		n := &mapNode{
			ID: "inventory-" + id, Name: name, Kind: d.Kind, IP: d.IP,
			MAC: strings.ToLower(d.MAC), Port: d.Port, State: "Configured",
		}
		n.addReport(d, id, s.Reports, zoneFor)
		inv.declared[id] = n
		if configured.below(id, "") {
			inv.parents[id] = configured[id]
		}
		if inv.parents[id] != "" {
			n.Evidence = "Declared"
		}
		inv.attach(d.Zone, inv.parents[id], n)
		if n.IP != "" || n.MAC != "" {
			inv.index[identity{d.Zone, n.IP, n.MAC}] = n
		}
		if n.IP != "" {
			inv.knownIP[n.IP] = true
		}
	}
	return inv
}

func (inv *inventory) attach(zone, parent string, n *mapNode) {
	a := attachment{zone, parent}
	inv.children[a] = append(inv.children[a], n)
}

// Use both identifiers when available. In particular, a new tenant of a
// reserved address must not inherit the previous device's name or port.
func (inv *inventory) observe(zone, ip, mac, name, state string) {
	mac = strings.ToLower(mac)
	key := identity{zone, ip, mac}
	n := inv.index[key]
	if n == nil && mac != "" {
		n = inv.index[identity{zone: zone, mac: mac}]
	}
	if n == nil && ip != "" {
		n = inv.index[identity{zone: zone, ip: ip}]
	}
	if n == nil {
		id := idSeparators.Replace(ip + "-" + mac)
		n = &mapNode{ID: "client-" + id, Kind: "device", Name: name}
		inv.attach(zone, "", n)
	}
	// Once matched, don't let an IP-only entry also absorb a conflicting MAC.
	delete(inv.index, identity{zone, n.IP, n.MAC})
	n.IP, n.MAC = ip, mac
	inv.index[key] = n
	inv.knownIP[ip] = true
	if n.Name == "" {
		n.Name = name
	}
	if state != "Neighbor" || n.State == "" || n.State == "Configured" {
		n.State = state
	}
	if n.State == "Leased" {
		n.Tone = "good"
	}
	if state == "Neighbor" && n.State != "Neighbor" {
		n.Detail = "Neighbor cache"
	}
}

// Only declared devices can have children. Sort siblings independently of
// map iteration and kernel dump order so an update doesn't move the tree.
func (inv *inventory) populate(parent *mapNode, zone, id string, address func(string) string) {
	nodes := inv.children[attachment{zone, id}]
	for _, child := range nodes {
		if key, ok := strings.CutPrefix(child.ID, "inventory-"); ok && key != "" {
			inv.populate(child, zone, key, address)
		}
		if child.Name == "" {
			child.Name = child.IP
		}
		child.IP = address(child.IP)
		parent.Count += 1 + child.Count
		parent.Children = append(parent.Children, *child)
	}
	slices.SortFunc(parent.Children, func(a, b mapNode) int {
		if (a.Kind == "device") != (b.Kind == "device") {
			if a.Kind == "device" {
				return 1
			}
			return -1
		}
		if a.Name == b.Name {
			return strings.Compare(a.ID, b.ID)
		}
		return strings.Compare(a.Name, b.Name)
	})
}
