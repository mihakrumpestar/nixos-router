package web

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"net/netip"
	"strings"
	"time"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

//go:embed templates/index.html
var page string

var dashboard = template.Must(template.New("page").Funcs(template.FuncMap{
	"duration":  duration,
	"splitRate": strings.Fields,
	"join":      func(items []string) string { return strings.Join(items, ", ") },
	"upper":     strings.ToUpper,
	"unix":      func(seconds int64) time.Time { return time.Unix(seconds, 0).UTC() },
	"health":    health,
	"cake":      cake,
	"service":   service,
	"portState": portState,
}).Parse(page))

// A frame shares these derived values across chart ranges and HTTP clients.
type dashboardView struct {
	status.Snapshot
	DHCP     dhcpView
	Topology topology
}

func newView(s status.Snapshot) *dashboardView {
	v := &dashboardView{Snapshot: s, DHCP: classify(s.DHCP, int64(s.Timestamp))}
	v.Topology = v.topology()
	return v
}

func (s *dashboardView) render(name string, w chartWindow) ([]byte, error) {
	view := struct {
		*dashboardView
		Window, Interval string
		Windows          []chartWindow
		Graphs           []graph
	}{
		dashboardView: s,
		Window:        w.ID,
		Interval:      w.Interval,
		Windows:       windows[:],
		Graphs:        w.graphs(&s.Snapshot),
	}
	var out bytes.Buffer
	err := dashboard.ExecuteTemplate(&out, name, view)
	return out.Bytes(), err
}

func (s *dashboardView) Updated() time.Time {
	return time.Unix(int64(s.Timestamp), 0).UTC()
}

// Configured subnets are disjoint. Keep the host bits and never invent a
// prefix for a remote address. Raw IPs still identify leases and reservations.
func (s *dashboardView) Address(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	for _, subnet := range s.Subnets {
		if subnet.Contains(addr) {
			return netip.PrefixFrom(addr, subnet.Bits()).String()
		}
	}
	return ip
}

func (s *dashboardView) DNSForwarders() []string {
	var labels []string
	for _, forwarder := range s.DNS.Forwarders {
		ip, _, _ := strings.Cut(forwarder, " ")
		labels = append(labels, s.Address(ip)+forwarder[len(ip):])
	}
	return labels
}

func duration(seconds int64) string {
	var parts []string
	for _, unit := range []struct {
		size int64
		name string
	}{{86400, "d"}, {3600, "h"}, {60, "m"}, {1, "s"}} {
		if seconds >= unit.size {
			parts = append(parts, fmt.Sprintf("%d%s", seconds/unit.size, unit.name))
			if len(parts) == 2 {
				break
			}
			seconds %= unit.size
		}
	}
	if len(parts) == 0 {
		return "0s"
	}
	return strings.Join(parts, " ")
}

type badge struct {
	Label, Detail, Tone string
}

func service(active, enabled bool) badge {
	if !enabled {
		return badge{Label: "Off"}
	}
	if active {
		return badge{Label: "Active", Tone: "good"}
	}
	return badge{Label: "Inactive", Tone: "bad"}
}

func cake(p status.Path) badge {
	if p.SQM == nil {
		return badge{Label: "Off"}
	}
	state := badge{Label: "Unknown"}
	if p.SQM.Active != nil {
		state = service(*p.SQM.Active, true)
	}
	state.Detail = fmt.Sprintf("↓ %s · ↑ %s", status.FormatRate(float64(p.SQM.DownloadKbit)*1000), status.FormatRate(float64(p.SQM.UploadKbit)*1000))
	return state
}

func health(p status.Path, fresh bool) badge {
	if !fresh || p.Healthy == nil {
		return badge{"Unknown", "No fresh probes", ""}
	}
	if !*p.Healthy || (p.FailedRounds != nil && *p.FailedRounds > 0) {
		state := badge{Label: "Down", Tone: "bad"}
		if *p.Healthy {
			state = badge{Label: "Degraded", Tone: "warn"}
		}
		if p.FailedRounds != nil {
			state.Detail = fmt.Sprintf("Failed rounds: %d", *p.FailedRounds)
		}
		return state
	}
	state := badge{Label: "Healthy", Tone: "good"}
	if p.StableSeconds != nil {
		state.Detail = "Stable " + duration(int64(*p.StableSeconds))
	}
	return state
}

func (s *dashboardView) Route() badge {
	if !s.WANFresh {
		return badge{"Unknown", "WAN probes are stale. The selected path is unknown.", "warn"}
	}
	for i, path := range s.Paths {
		if s.Preferred == nil || path.Name != *s.Preferred {
			continue
		}
		if i != 0 {
			first := s.Paths[0]
			label := health(first, true).Label
			reason := fmt.Sprintf("%s health: %s.", first.Name, strings.ToLower(label))
			if label == "Healthy" && first.StableSeconds != nil && *first.StableSeconds < s.RecoverySeconds {
				reason = fmt.Sprintf("%s recovering: %ds of %ds stable.", first.Name, *first.StableSeconds, s.RecoverySeconds)
			}
			return badge{path.Name, "Failover for new connections. " + reason, "warn"}
		}
		if path.Healthy == nil || !*path.Healthy {
			return badge{path.Name, "Selected path has no confirmed healthy probe.", "warn"}
		}
		if path.FailedRounds != nil && *path.FailedRounds > 0 {
			return badge{path.Name, fmt.Sprintf("%d of %d probe rounds failed.", *path.FailedRounds, s.FailureRounds), "warn"}
		}
		return badge{path.Name, "Highest priority for new connections.", "good"}
	}
	return badge{"None", "No WAN selected for new connections.", "bad"}
}
