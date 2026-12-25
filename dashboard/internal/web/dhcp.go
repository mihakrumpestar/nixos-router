package web

import (
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

type dhcpView struct {
	Enabled, Active bool
	Reservations    []reservation
	Leases          []lease
}

type reservation struct {
	status.Reservation
	Leased bool
}

type lease struct {
	status.Lease
	Static bool
}

// Match both IP and MAC. Hostname fallback and lease state belong to the
// rendered page only, never to the collector's JSON.
func classify(d status.DHCP, now int64) dhcpView {
	view := dhcpView{
		Enabled:      d.Enabled,
		Active:       d.Active,
		Reservations: make([]reservation, len(d.Reservations)),
	}
	byIP := make(map[string]*reservation, len(d.Reservations))
	for i, r := range d.Reservations {
		view.Reservations[i].Reservation = r
		byIP[r.IP] = &view.Reservations[i]
	}
	if d.Leases == nil {
		return view // Unavailable, distinct from an empty list.
	}
	view.Leases = make([]lease, len(d.Leases))
	for i, l := range d.Leases {
		r := byIP[l.IP]
		matched := r != nil && strings.EqualFold(r.MAC, l.MAC)
		if matched {
			r.Leased = l.Expires > now
			if l.Hostname == "" {
				l.Hostname = r.Hostname
			}
		}
		view.Leases[i] = lease{Lease: l, Static: matched}
	}
	return view
}
