package web

import (
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

type dhcpView struct {
	Enabled, Active bool
	Reservations    []reservation
	Leases          []lease // Active only, also used by the network map.
	Rows            []lease // Active first, then recent history.
}

type reservation struct {
	status.Reservation
	Leased bool
}

type lease struct {
	status.Lease
	Static bool
	Reason string
	Ended  int64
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
	if d.Leases == nil && d.Past == nil {
		return view // Unavailable, distinct from an empty list.
	}
	view.Rows = make([]lease, 0, len(d.Leases)+len(d.Past))
	classifyLease := func(l status.Lease) lease {
		r := byIP[l.IP]
		matched := r != nil && strings.EqualFold(r.MAC, l.MAC)
		if matched && l.Hostname == "" {
			l.Hostname = r.Hostname
		}
		return lease{Lease: l, Static: matched}
	}
	for _, l := range d.Leases {
		row := classifyLease(l)
		if row.Static && l.Expires > now {
			byIP[l.IP].Leased = true
		}
		view.Rows = append(view.Rows, row)
	}
	if d.Leases != nil {
		view.Leases = view.Rows
	}
	for _, l := range d.Past {
		row := classifyLease(l.Lease)
		row.Reason, row.Ended = l.Reason, l.Ended
		view.Rows = append(view.Rows, row)
	}
	return view
}
