package web

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestLeaseHistoryIsTableOnly(t *testing.T) {
	s := sampleNetwork(t)
	before := newView(s)
	s.DHCP.Past = []status.PastLease{
		{Lease: status.Lease{IP: "10.77.1.6", MAC: "02:00:00:00:00:BB", Expires: 300}, Reason: "Released"},
		{Lease: status.Lease{IP: "10.77.1.6", MAC: "02:00:00:00:00:dd", Hostname: "visitor", Expires: 20}, Reason: "Expired", Ended: 20},
	}
	after := newView(s)
	if !reflect.DeepEqual(before.Topology, after.Topology) ||
		!reflect.DeepEqual(before.DHCP.Reservations, after.DHCP.Reservations) ||
		!reflect.DeepEqual(before.DHCP.Leases, after.DHCP.Leases) {
		t.Fatal("historical leases changed current network membership or reservation state")
	}
	rows := after.DHCP.Rows
	if len(rows) != len(s.DHCP.Leases)+2 || rows[0].Reason != "" {
		t.Fatalf("want active leases first, followed by history: %+v", rows)
	}
	fixed, dynamic := rows[len(rows)-2], rows[len(rows)-1]
	if !fixed.Static || fixed.Hostname != "desk" || fixed.Ended != 0 || fixed.Reason != "Released" ||
		dynamic.Static || dynamic.Hostname != "visitor" || dynamic.Ended != 20 || s.DHCP.Past[0].Hostname != "" {
		t.Fatalf("bad history classification: %+v, %+v", fixed, dynamic)
	}

	s.DHCP.Leases = []status.Lease{}
	historyOnly := newView(s)
	if len(historyOnly.DHCP.Rows) != 2 || !historyOnly.Topology.LeasesAvailable || historyOnly.DHCP.Reservations[1].Leased {
		t.Fatal("an empty active set must not hide history or mark a released reservation leased")
	}
}

func TestPastLeaseTimes(t *testing.T) {
	s := sampleNetwork(t)
	s.DHCP.Leases = []status.Lease{}
	s.DHCP.Past = []status.PastLease{
		{Lease: status.Lease{IP: "10.77.1.7", Hostname: "visitor", Expires: 300}, Reason: "Released"},
		{Lease: status.Lease{IP: "10.77.1.8", Expires: 20}, Reason: "Expired", Ended: 20},
	}
	checkView(t, s, `data-state="past"`, "Released", "Expired", `datetime="1970-01-01T00:00:20Z"`, "10.77.1.7/24")
	page, err := newView(s).render("page", windows[0])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(page, []byte(`datetime="1970-01-01T00:05:00Z"`)) || bytes.Contains(page, []byte(`datetime="1970-01-01T00:00:00Z"`)) {
		t.Error("release without an end time must not show the scheduled expiry or Unix epoch")
	}
}
