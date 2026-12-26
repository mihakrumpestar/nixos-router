package web

import (
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

// Bind a fresh reported identity before matching DHCP and neighbors. This
// prevents a different tenant of a configured IP from taking over the device.
func (n *mapNode) addReport(d status.Device, id string, reports map[string]status.Report, zoneFor func(string) string) {
	if d.Management == "http" || d.Management == "https" {
		if ip, err := netip.ParseAddr(d.IP); err == nil && ip.Is4() {
			n.ManagementURL = d.Management + "://" + d.IP
		}
	}
	r, ok := reports[id]
	if d.Interval <= 0 || !ok ||
		(r.IP != "" && d.IP != "" && r.IP != d.IP) ||
		(r.MAC != "" && d.MAC != "" && !strings.EqualFold(r.MAC, d.MAC)) {
		return
	}
	n.Report = &r
	if d.Label == "" && r.Hostname != "" {
		n.Name = r.Hostname
	}
	if !r.Stale {
		if n.MAC == "" {
			n.MAC = strings.ToLower(r.MAC)
		}
		if n.IP == "" && zoneFor(r.IP) == d.Zone {
			n.IP = r.IP
		}
	}
}

type station struct{ zone, mac string }

type link struct {
	parent, port string
	direct       bool
	ip, hostname string
	source       *status.Port
}

func (inv *inventory) observations(s status.Snapshot, zoneFor func(string) string) map[station][]link {
	router := make(map[string]bool)
	for _, mac := range s.LANMACs {
		router[strings.ToLower(mac)] = true
	}
	isRouter := func(mac string) bool { return mac != "" && router[strings.ToLower(mac)] }
	seen := make(map[station][]link)
	for id, d := range s.Devices {
		if d.Interval <= 0 {
			continue
		}
		n := inv.declared[id]
		switch {
		case n.Report == nil:
			n.State, n.Tone = "Unavailable", "warn"
			continue
		case n.Report.Stale:
			n.State, n.Tone = "Stale", "warn"
			continue
		default:
			n.State, n.Tone = "Polled", "good"
		}
		if n.Kind == "device" {
			continue // Only infrastructure can be a parent.
		}
		add := func(mac string, l link) {
			key := station{d.Zone, strings.ToLower(mac)}
			if key.mac != "" && key.mac != n.MAC && !router[key.mac] {
				seen[key] = append(seen[key], l)
			}
		}
		for _, c := range n.Report.Clients {
			if c.IP == "" || zoneFor(c.IP) == d.Zone {
				add(c.MAC, link{parent: id, port: c.Port, direct: true, ip: c.IP, hostname: c.Hostname})
			}
		}
		for i := range n.Report.Ports {
			p := &n.Report.Ports[i]
			if p.Uplink || (p.Up != nil && !*p.Up) || isRouter(p.PeerMAC) || slices.ContainsFunc(p.MACs, isRouter) {
				continue
			}
			add(p.PeerMAC, link{parent: id, port: p.Name, direct: true, source: p})
			for _, mac := range p.MACs {
				add(mac, link{parent: id, port: p.Name, source: p})
			}
		}
	}
	return seen
}

const maxDiscovered = 1024

func (inv *inventory) links(s status.Snapshot, zoneFor func(string) string) bool {
	seen := inv.observations(s, zoneFor)
	if len(seen) == 0 {
		return false
	}

	// Match a MAC only within the reporting device's zone. A trunk can
	// expose other networks, so don't manufacture a second copy elsewhere.
	known := make(map[string]bool)
	for _, n := range inv.declared {
		if n.Report != nil {
			// Even an obsolete interface address isn't a new client.
			known[strings.ToLower(n.Report.MAC)] = true
		}
	}
	nodes := make(map[station]*mapNode)
	for a, children := range inv.children {
		for _, n := range children {
			known[n.MAC] = true
			k := station{a.zone, n.MAC}
			if _, duplicate := nodes[k]; duplicate {
				nodes[k] = nil // Multiple addresses, no unique target.
			} else {
				nodes[k] = n
			}
		}
	}
	candidates := make(map[*mapNode][]link)
	for k, n := range nodes {
		if n != nil && n.Kind != "device" {
			candidates[n] = seen[k]
		}
	}
	parents, chosen, upstream := inv.branches(candidates)
	zones := make(map[string]int)
	claims := make(map[string]string)
	type candidate struct {
		station
		direct bool
	}
	order := make([]candidate, 0, len(seen))
	for k, links := range seen {
		zones[k.mac]++
		c := candidate{station: k}
		for _, l := range links {
			if l.direct && !upstream[l.source] {
				c.direct = true
			}
			if l.ip != "" {
				if mac, ok := claims[l.ip]; ok && mac != k.mac {
					claims[l.ip] = ""
				} else {
					claims[l.ip] = k.mac
				}
			}
		}
		order = append(order, c)
	}
	// A full forwarding table must not crowd out direct associations.
	// Break ties by MAC, not the order of the poll or map iteration.
	slices.SortFunc(order, func(a, b candidate) int {
		if a.direct != b.direct {
			if a.direct {
				return -1
			}
			return 1
		}
		return strings.Compare(a.mac, b.mac)
	})
	discovered, limited := 0, false
	for _, c := range order {
		k := c.station
		n := nodes[k]
		if n != nil && n.Kind != "device" {
			continue
		}
		links := slices.DeleteFunc(seen[k], func(l link) bool { return upstream[l.source] })
		if len(links) == 0 {
			continue
		}
		if n == nil && (known[k.mac] || zones[k.mac] != 1) {
			continue
		}
		l, ok := parents.choose(n, links)
		// Only an uncontested association can complete an IP-only
		// inventory entry. Never replace another client's identifiers.
		if ok && l.ip != "" && (n == nil || n.IP == "") {
			if claims[l.ip] != k.mac {
				continue
			}
			if inv.knownIP[l.ip] {
				target := inv.index[identity{zone: k.zone, ip: l.ip}]
				if n != nil || target == nil || target.Kind != "device" {
					continue
				}
				target.MAC = k.mac
				n = target
			}
		}
		if n == nil {
			if discovered == maxDiscovered {
				limited = true
				continue
			}
			discovered++
			n = &mapNode{
				ID: "client-" + idSeparators.Replace(k.mac), Kind: "device",
				MAC: k.mac, Name: k.mac, State: "Observed",
			}
			inv.attach(k.zone, "", n)
		}
		if ok {
			chosen[n] = l
		}
	}
	inv.place(chosen)
	return limited
}

// Keep the same depth limit as the configured inventory. Parent chains
// come from independent reports and can include reciprocal observations.
const maxLevels = 16

type branches map[string]string

func (parents branches) below(id, ancestor string) bool {
	for range maxLevels {
		if id == ancestor {
			return true
		}
		if id == "" {
			break
		}
		id = parents[id]
	}
	return id == ancestor
}

// Direct evidence outranks forwarding tables. Among learned paths there
// must be one port on the deepest switch and all others must be upstream.
func (parents branches) choose(n *mapNode, links []link) (link, bool) {
	var best link
	for _, l := range links {
		if l.direct {
			best = l
			break
		}
		if best.parent == "" || parents.below(l.parent, best.parent) {
			best = l
		}
	}
	for _, l := range links {
		if l.direct != best.direct {
			continue
		}
		if l.ip != "" && n != nil && n.IP != "" && l.ip != n.IP {
			return link{}, false
		}
		if l != best && (l.direct || l.parent == best.parent || !parents.below(best.parent, l.parent)) {
			return link{}, false
		}
	}
	return best, best.parent != ""
}

func (inv *inventory) branches(candidates map[*mapNode][]link) (branches, map[*mapNode]link, map[*status.Port]bool) {
	parents := maps.Clone(inv.parents)
	chosen := make(map[*mapNode]link)
	upstream := make(map[*status.Port]bool)
	// Resolve infrastructure in batches, never according to map order.
	// A newly established branch can disambiguate a more distant switch.
	for round := range maxLevels {
		// Once the upstream neighbor is known, ignore the whole port,
		// not just the entry that points back toward the router.
		for id, n := range inv.declared {
			for _, l := range candidates[n] {
				if l.source != nil && parents.below(l.parent, id) {
					upstream[l.source] = true
				}
			}
		}
		next := make(map[string]link)
		for id, n := range inv.declared {
			if parents[id] != "" {
				continue
			}
			links := slices.DeleteFunc(candidates[n], func(l link) bool { return upstream[l.source] })
			candidates[n] = links
			if l, ok := parents.choose(n, links); ok && (round > 0 || l.direct) {
				next[id] = l
			}
		}
		if round > 0 && len(next) == 0 {
			break
		}
		for id, l := range next {
			parents[id] = l.parent
			chosen[inv.declared[id]] = l
		}
	}
	// Reject entire cyclic or over-deep proposals, preserving declarations.
	reject := make(map[string]bool)
	for id, n := range inv.declared {
		if upstream[chosen[n].source] {
			reject[id] = true
		}
		if !parents.below(id, "") {
			for range maxLevels {
				reject[id] = true
				id = parents[id]
			}
		}
	}
	for id := range reject {
		parents[id] = inv.parents[id]
		delete(chosen, inv.declared[id])
	}
	return parents, chosen, upstream
}

func (inv *inventory) place(chosen map[*mapNode]link) {
	for root, children := range inv.children {
		if root.parent != "" {
			continue
		}
		remaining := children[:0]
		for _, n := range children {
			l, ok := chosen[n]
			if !ok {
				remaining = append(remaining, n)
				continue
			}
			if n.Port == "" {
				n.Port = l.port
			}
			if n.IP == "" {
				n.IP = l.ip
			}
			if (n.Name == "" || n.Name == n.MAC) && l.hostname != "" {
				n.Name = l.hostname
			}
			switch {
			case !l.direct:
				n.Evidence = "Learned"
				if n.Detail != "" {
					n.Detail += " · "
				}
				n.Detail += "Inferred from forwarding table"
			case l.source != nil:
				n.Evidence = "Direct peer"
			case inv.declared[l.parent].Kind == "access-point":
				n.Evidence = "Wi-Fi association"
			default:
				n.Evidence = "Direct association"
			}
			inv.attach(root.zone, l.parent, n)
		}
		inv.children[root] = remaining
	}
}
