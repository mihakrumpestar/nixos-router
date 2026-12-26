package collector

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestLANNeighbors(t *testing.T) {
	links := map[uint32]string{1: "lan0", 2: "lan0.20", 3: "wan0"}
	zones := map[string]status.Zone{
		"home": {
			Interface: "lan0", Subnet: "10.0.0.0/24", VIP: "10.0.0.1",
			Addresses: map[string]string{"a": "10.0.0.2", "b": "10.0.0.3"},
		},
		"guest": {Interface: "lan0.20", Subnet: "10.0.20.0/25", VIP: "10.0.20.1"},
	}
	entry := func(index uint32, state uint16, ip, mac []byte) netlink.Message {
		header := make([]byte, unix.SizeofNdMsg)
		header[0] = unix.AF_INET
		binary.NativeEndian.PutUint32(header[4:], index)
		binary.NativeEndian.PutUint16(header[8:], state)
		return netlink.Message{Data: append(header, wireAttrs(t,
			netlink.Attribute{Type: unix.NDA_DST, Data: ip},
			netlink.Attribute{Type: unix.NDA_LLADDR, Data: mac},
		)...)}
	}
	ip := []byte{10, 0, 0, 42}
	mac := []byte{2, 0, 0, 0, 0, 0xab}
	valid := entry(1, unix.NUD_REACHABLE, ip, mac)
	ipv6 := entry(1, unix.NUD_REACHABLE, ip, mac)
	ipv6.Data[0] = unix.AF_INET6
	ignored := []netlink.Message{
		ipv6,
		entry(2, unix.NUD_STALE, ip, mac), // valid address, wrong LAN
		entry(3, unix.NUD_STALE, ip, mac),
		entry(4, unix.NUD_STALE, ip, mac),
		entry(2, unix.NUD_STALE, []byte{10, 0, 20, 127}, mac), // directed broadcast
		entry(1, unix.NUD_STALE, []byte{224, 0, 0, 1}, mac),
		entry(1, unix.NUD_STALE, ip[:3], mac),
		entry(1, unix.NUD_STALE, ip, mac[:5]),
		entry(1, unix.NUD_STALE, ip, make([]byte, 6)),
		entry(1, unix.NUD_STALE, ip, []byte{1, 0, 0, 0, 0, 1}),
	}
	for _, host := range []byte{0, 1, 2, 3, 255} {
		ignored = append(ignored, entry(1, unix.NUD_STALE, []byte{10, 0, 0, host}, mac))
	}
	for _, state := range []uint16{unix.NUD_NONE, unix.NUD_FAILED, unix.NUD_INCOMPLETE, unix.NUD_NOARP} {
		ignored = append(ignored, entry(1, state, ip, mac))
	}
	if got, err := parseNeighbors(links, zones, ignored); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("want empty cache, got %v, %v", got, err)
	}
	want := []status.Neighbor{
		{Zone: "home", IP: "10.0.0.42", MAC: "02:00:00:00:00:ab"},
		{Zone: "guest", IP: "10.0.20.10", MAC: "02:00:00:00:00:ab"},
	}
	for _, state := range []uint16{unix.NUD_STALE, unix.NUD_DELAY, unix.NUD_PROBE, unix.NUD_PERMANENT} {
		msgs := append(ignored, valid, entry(2, state, []byte{10, 0, 20, 10}, mac))
		if got, err := parseNeighbors(links, zones, msgs); err != nil || !slices.Equal(got, want) {
			t.Errorf("state %d: got %v, %v; want %v", state, got, err, want)
		}
	}
	for _, bad := range [][]netlink.Message{
		{valid, {Data: []byte{unix.AF_INET}}},
		{valid, {Data: valid.Data[:len(valid.Data)-5]}},
		slices.Repeat([]netlink.Message{valid}, 1025),
	} {
		if got, err := parseNeighbors(links, zones, bad); err == nil || got != nil {
			t.Error("published partial or oversized cache")
		}
	}
}
