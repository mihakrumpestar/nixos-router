package web

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

// From is on the resolved parent, To is the device's own upstream port.
// Either end may be unknown. These observations never change placement.
type mapLink struct {
	From, To, FromID, ToID string
	State, Tone, Speed     string
	Title                  string
	Wireless               bool
	Rate                   *linkRate
}

type mapPortTile struct {
	Name, Label, ID, State, Tone, Title string
}

type linkRate struct {
	Down, Up, Window, Title string
}

// Down is always toward the leaves. On the parent's port this is TX,
// while on the child's uplink it is RX. Never add both ends of a link.
func measuredRate(r status.PortRate, parent bool, source string) *linkRate {
	if r.Seconds <= 0 || (r.RX == nil && r.TX == nil) {
		return nil
	}
	rate := &linkRate{Title: source, Window: fmt.Sprintf("%gs avg", r.Seconds)}
	if r.RX != nil {
		rate.Down = status.FormatRate(*r.RX)
	}
	if r.TX != nil {
		rate.Up = status.FormatRate(*r.TX)
	}
	if parent {
		rate.Down, rate.Up = rate.Up, rate.Down
	}
	return rate
}

func liveLink(source, down, up string) *mapLink {
	// Path counters can also contain "Sampling…" or "Counter reset".
	if !strings.HasSuffix(down, "bit/s") {
		down = ""
	}
	if !strings.HasSuffix(up, "bit/s") {
		up = ""
	}
	if down == "" && up == "" {
		return nil
	}
	return &mapLink{Title: source, Rate: &linkRate{Down: down, Up: up, Window: "Live", Title: source}}
}

func (n *mapNode) portRate(name string, parent bool) *linkRate {
	if n.Report == nil || n.Report.Stale || name == "" {
		return nil
	}
	return measuredRate(n.Report.Rates[name], parent, n.Name+" · port "+name+" · average between device polls")
}

func portState(up *bool) string {
	if up == nil {
		return "Unknown"
	}
	if *up {
		return "Up"
	}
	return "Down"
}

func linkTone(state string) string {
	switch state {
	case "Up", "Associated":
		return "good"
	case "Down":
		return "bad"
	case "Stale", "Conflict":
		return "warn"
	}
	return ""
}

func linkSpeed(p *status.Port) string {
	if p == nil || p.SpeedMbps <= 0 || (p.Up != nil && !*p.Up) {
		return ""
	}
	if p.SpeedMbps >= 1000 {
		return fmt.Sprintf("%g Gbps", float64(p.SpeedMbps)/1000)
	}
	return fmt.Sprintf("%d Mbps", p.SpeedMbps)
}

func (n *mapNode) portID(i int) string {
	return fmt.Sprintf("port-%s-%d", n.ID, i)
}

// An uplink flag, a direct peer or an upstream MAC identifies the local
// interface, not necessarily a direct cable. Never pick between candidates.
func (n *mapNode) upstreamPort(parentMAC, routerMAC string) (*status.Port, string) {
	if n.Report == nil || n.Report.Stale || (n.Kind != "switch" && n.Kind != "access-point") {
		return nil, ""
	}
	upstream := func(mac string) bool {
		return mac != "" && (strings.EqualFold(mac, parentMAC) || strings.EqualFold(mac, routerMAC))
	}
	var found *status.Port
	var id string
	for i := range n.Report.Ports {
		p := &n.Report.Ports[i]
		if !p.Uplink && p.Up != nil && !*p.Up {
			continue
		}
		if !p.Uplink && !upstream(p.PeerMAC) && !slices.ContainsFunc(p.MACs, upstream) {
			continue
		}
		if found != nil {
			return nil, ""
		}
		found, id = p, n.portID(i)
	}
	return found, id
}

func incomingLink(parent, n *mapNode, routerMAC string) *mapLink {
	l := mapLink{Wireless: n.Evidence == "Wi-Fi association"}
	var from *status.Port
	if parent.Kind != "zone" && n.Port != "" {
		l.From = n.Port
		if parent.Report != nil {
			for i := range parent.Report.Ports {
				if p := &parent.Report.Ports[i]; p.Name == n.Port {
					from, l.FromID = p, parent.portID(i)
					break
				}
			}
		}
	}
	to, id := n.upstreamPort(parent.MAC, routerMAC)
	if to != nil {
		l.To, l.ToID = to.Name, id
	}
	if l.From == "" && to == nil && !l.Wireless {
		return nil
	}

	var labels []string
	if l.From != "" {
		label := "port " + l.From
		if l.Wireless {
			label = l.From
		}
		labels = append(labels, parent.Name+" · "+label)
	}
	if to != nil {
		labels = append(labels, n.Name+" · uplink "+to.Name)
	} else {
		labels = append(labels, n.Name)
	}
	l.Title = strings.Join(labels, " to ")
	switch {
	case l.Wireless:
		// A radio's capacity isn't the station's negotiated rate.
		l.State = "Associated"
	case l.From != "" && parent.Report != nil && parent.Report.Stale:
		l.State = "Stale"
	default:
		l.State, l.Speed = linkReadings(from, to)
		if l.State != "Conflict" && l.State != "Down" {
			l.Rate = n.portRate(l.To, false)
		}
	}
	l.Tone = linkTone(l.State)
	l.Title += " · " + l.State
	if l.Speed != "" {
		l.Title += " · " + l.Speed
	}
	return &l
}

// Never silently pick one side when both ends report incompatible values.
func linkReadings(from, to *status.Port) (state, speed string) {
	var up *bool
	for _, p := range []*status.Port{from, to} {
		if p == nil {
			continue
		}
		if p.Up != nil {
			if up != nil && *up != *p.Up {
				return "Conflict", ""
			}
			up = p.Up
		}
		if rate := linkSpeed(p); rate != "" {
			if speed != "" && speed != rate {
				return "Conflict", ""
			}
			speed = rate
		}
	}
	if up != nil && !*up {
		speed = ""
	}
	return portState(up), speed
}

func (n *mapNode) indexPortTiles() {
	if n.Report == nil || (n.Kind != "switch" && n.Kind != "access-point") {
		return
	}
	const limit = 12
	for i, p := range n.Report.Ports {
		children := n.Attachments[p.Name]
		uplink := n.Link != nil && n.Link.To == p.Name
		if i >= limit && len(children) == 0 && !uplink {
			n.MorePorts++
			continue
		}
		// A shared port's aggregate is not an individual client's rate.
		if len(children) == 1 {
			l := children[0].Link
			if l != nil && l.Rate == nil && !l.Wireless && l.State != "Down" && l.State != "Conflict" {
				l.Rate = n.portRate(p.Name, true)
			}
		}
		state := portState(p.Up)
		if n.Report.Stale {
			state = "Stale"
		}
		labels := []string{"Port " + p.Name, state}
		if speed := linkSpeed(&p); !n.Report.Stale && speed != "" {
			labels = append(labels, speed)
		}
		if uplink {
			labels = append(labels, "Uplink toward "+n.Parent)
		}
		for _, child := range children {
			labels = append(labels, child.Name)
		}
		label := p.Name
		if radio, ok := strings.CutPrefix(p.Name, "Radio "); ok && n.Kind == "access-point" {
			label = "R" + radio
		}
		n.PortTiles = append(n.PortTiles, mapPortTile{
			Name: p.Name, Label: label, ID: n.portID(i), State: state, Tone: linkTone(state), Title: strings.Join(labels, " · "),
		})
	}
}
