package collector

import (
	"encoding/binary"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func wireAttrs(t *testing.T, attrs ...netlink.Attribute) []byte {
	t.Helper()
	b, err := netlink.MarshalAttributes(attrs)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLANMACs(t *testing.T) {
	link := func(index uint32, name string, mac []byte) netlink.Message {
		header := make([]byte, unix.SizeofIfInfomsg)
		binary.NativeEndian.PutUint32(header[4:], index)
		return netlink.Message{Data: append(header, wireAttrs(t,
			netlink.Attribute{Type: unix.IFLA_ADDRESS, Data: mac},
			netlink.Attribute{Type: unix.IFLA_IFNAME, Data: []byte(name + "\x00")},
		)...)}
	}
	dump, err := parseLinks([]netlink.Message{
		link(1, "wan", []byte{2, 0, 0, 0, 0, 1}),
		link(2, "lan0", []byte{2, 0, 0, 0, 0, 0xab}),
		link(3, "lan1", make([]byte, 6)),
	}, map[string]status.Zone{
		"office": {Interface: "lan0"}, "guest": {Interface: "lan1"}, "other": {Interface: "lan2"},
	})
	if err != nil || dump.names[1] != "wan" || dump.names[3] != "lan1" || !maps.Equal(dump.macs, map[string]string{"office": "02:00:00:00:00:ab"}) {
		t.Fatalf("links = %v, err = %v", dump, err)
	}
}

func TestLANRates(t *testing.T) {
	const base = uint64(1 << 40)
	sample := func(index uint32, rx, tx uint64) map[string]linkStats {
		header := make([]byte, unix.SizeofIfInfomsg)
		binary.NativeEndian.PutUint32(header[4:], index)
		stats := binary.NativeEndian.AppendUint64(make([]byte, 16), rx)
		stats = binary.NativeEndian.AppendUint64(stats, tx)
		attrs := wireAttrs(t, netlink.Attribute{Type: unix.IFLA_STATS64, Data: stats},
			netlink.Attribute{Type: unix.IFLA_IFNAME, Data: []byte("lan0\x00")})
		d, err := parseLinks([]netlink.Message{{Data: append(header, attrs...)}}, map[string]status.Zone{"lan": {Interface: "lan0"}})
		if err != nil {
			t.Fatal(err)
		}
		return d.stats
	}
	var c collector
	now := time.Now()
	c.updateLAN(now, sample(3, base, 0))
	if c.LANRates != nil {
		t.Fatal("first sample has no rate")
	}
	c.updateLAN(now.Add(2*time.Second), sample(3, base+100, 0))
	r := c.LANRates["lan"]
	if r.Seconds != 2 || r.RX == nil || *r.RX != 400 || r.TX == nil || *r.TX != 0 {
		t.Fatalf("LAN rate: %+v", r)
	}
	for i, stats := range []map[string]linkStats{sample(3, 10, 30), sample(4, 20, 40), nil, sample(4, 100, 200)} {
		c.updateLAN(now.Add(time.Duration(i+3)*time.Second), stats)
		if c.LANRates != nil {
			t.Fatalf("bad baseline at step %d", i)
		}
	}
	c.updateLAN(now.Add(10*time.Second), sample(4, 110, 220))
	if c.LANRates != nil {
		t.Fatal("averaged over sampling gap")
	}
}

func TestCakeQueues(t *testing.T) {
	link := make([]byte, unix.SizeofIfInfomsg)
	binary.NativeEndian.PutUint32(link[4:], 27)
	dump, err := parseLinks([]netlink.Message{{Data: append(link, wireAttrs(t,
		netlink.Attribute{Type: unix.IFLA_IFNAME, Data: []byte("lan0\x00")},
	)...)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	links := dump.names
	qdisc := func(kind string, parent uint32, options []byte) netlink.Message {
		header := make([]byte, 20)
		binary.NativeEndian.PutUint32(header[4:], 27)
		binary.NativeEndian.PutUint32(header[8:], 0x80010000)
		binary.NativeEndian.PutUint32(header[12:], parent)
		return netlink.Message{Data: append(header, wireAttrs(t,
			netlink.Attribute{Type: unix.TCA_KIND, Data: []byte(kind + "\x00")},
			netlink.Attribute{Type: unix.TCA_OPTIONS, Data: options},
		)...)}
	}
	rate := netlink.Attribute{Type: 2, Data: binary.NativeEndian.AppendUint64(nil, 5_000_000_000)}
	ingress := netlink.Attribute{Type: 15, Data: binary.NativeEndian.AppendUint32(nil, 1)}
	down := qdisc("cake", 0x1000a, wireAttrs(t, rate, ingress))
	up := qdisc("cake", 0x10001, wireAttrs(t, rate, netlink.Attribute{Type: 15, Data: make([]byte, 4)}))
	got, err := parseQueues(links, []netlink.Message{qdisc("pfifo", 0xffffffff, []byte{42}), down, up})
	want := []queue{
		{Interface: "lan0", Parent: 0x1000a, Bandwidth: 5_000_000_000, Ingress: true},
		{Interface: "lan0", Parent: 0x10001, Bandwidth: 5_000_000_000},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	for _, invalid := range []netlink.Message{
		{Data: make([]byte, 19)},
		{Data: make([]byte, 20)},
		qdisc("cake", 0x10001, wireAttrs(t, ingress)),
		qdisc("cake", 0x10001, wireAttrs(t, netlink.Attribute{Type: 2, Data: []byte{1}})),
	} {
		if got, err := parseQueues(links, []netlink.Message{up, invalid}); err == nil || got != nil {
			t.Errorf("partial queue dump: got %v, %v", got, err)
		}
	}
	if _, err := parseQueues(nil, []netlink.Message{up}); err == nil {
		t.Error("accepted a CAKE queue without a matching link")
	}
	if got, err := parseQueues(links, nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty queue dump: got %v, %v", got, err)
	}
}

func TestRouterCounters(t *testing.T) {
	object := func(family byte, table, name string, typ uint32, data []byte) netlink.Message {
		attrs := wireAttrs(t,
			netlink.Attribute{Type: unix.NFTA_OBJ_TABLE, Data: []byte(table + "\x00")},
			netlink.Attribute{Type: unix.NFTA_OBJ_NAME, Data: []byte(name + "\x00")},
			netlink.Attribute{Type: unix.NFTA_OBJ_TYPE, Data: binary.BigEndian.AppendUint32(nil, typ)},
			netlink.Attribute{Type: unix.NFTA_OBJ_DATA, Data: data},
		)
		return netlink.Message{Data: append([]byte{family, 0, 0, 7}, attrs...)}
	}
	values := wireAttrs(t,
		netlink.Attribute{Type: unix.NFTA_COUNTER_BYTES, Data: binary.BigEndian.AppendUint64(nil, 1<<42+37)},
		netlink.Attribute{Type: unix.NFTA_COUNTER_PAD},
		netlink.Attribute{Type: unix.NFTA_COUNTER_PACKETS, Data: binary.BigEndian.AppendUint64(nil, 1<<33+4)},
	)
	valid := object(unix.NFPROTO_INET, "router", "wan_rx", unix.NFT_OBJECT_COUNTER, values)
	got, err := parseCounters([]netlink.Message{
		valid,
		object(unix.NFPROTO_INET, "router", "idle", unix.NFT_OBJECT_COUNTER, wireAttrs(t,
			netlink.Attribute{Type: unix.NFTA_COUNTER_BYTES, Data: make([]byte, 8)},
			netlink.Attribute{Type: unix.NFTA_COUNTER_PACKETS, Data: make([]byte, 8)},
		)),
		object(unix.NFPROTO_IPV4, "router", "ipv4", unix.NFT_OBJECT_COUNTER, values),
		object(unix.NFPROTO_INET, "other", "other_rx", unix.NFT_OBJECT_COUNTER, values),
		object(unix.NFPROTO_INET, "router", "quota", unix.NFT_OBJECT_QUOTA, nil),
	})
	want := map[string]counter{"wan_rx": {Bytes: 1<<42 + 37, Packets: 1<<33 + 4}, "idle": {}}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	for _, invalid := range []netlink.Message{
		{Data: []byte{unix.NFPROTO_INET}},
		{Data: []byte{unix.NFPROTO_INET, 0, 0, 0}},
		object(unix.NFPROTO_INET, "router", "bad", unix.NFT_OBJECT_COUNTER, values[:12]),
		object(unix.NFPROTO_INET, "router", "bad", unix.NFT_OBJECT_COUNTER, values[:len(values)-1]),
	} {
		if got, err := parseCounters([]netlink.Message{valid, invalid}); err == nil || got != nil {
			t.Errorf("partial counter dump: got %v, %v", got, err)
		}
	}
}
