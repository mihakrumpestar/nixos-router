package collector

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func readNeighbors(links map[uint32]string, zones map[string]status.Zone) ([]status.Neighbor, error) {
	// Dump existing IPv4 mappings only. Never resolve an address or send a probe.
	req := make([]byte, unix.SizeofNdMsg)
	req[0] = unix.AF_INET
	msgs, err := netlinkDump(unix.NETLINK_ROUTE, unix.RTM_GETNEIGH, req)
	if err != nil {
		return nil, err
	}
	return parseNeighbors(links, zones, msgs)
}

func parseNeighbors(links map[uint32]string, zones map[string]status.Zone, msgs []netlink.Message) ([]status.Neighbor, error) {
	type lan struct {
		name   string
		prefix netip.Prefix
	}
	lans := make(map[string]lan)
	routers := make(map[string]bool)
	for name, z := range zones {
		prefix, err := netip.ParsePrefix(z.Subnet)
		if err != nil || !prefix.Addr().Is4() || z.Interface == "" {
			return nil, errors.New("invalid LAN zone")
		}
		lans[z.Interface] = lan{name, prefix}
		routers[z.VIP] = true
		for _, ip := range z.Addresses {
			routers[ip] = true
		}
	}
	neighbors := make([]status.Neighbor, 0)
	for _, m := range msgs {
		if len(m.Data) < unix.SizeofNdMsg {
			return nil, errors.New("short neighbor header")
		}
		index := binary.NativeEndian.Uint32(m.Data[4:])
		zone, ok := lans[links[index]]
		if !ok || m.Data[0] != unix.AF_INET {
			continue
		}
		switch binary.NativeEndian.Uint16(m.Data[8:]) {
		case unix.NUD_REACHABLE, unix.NUD_STALE, unix.NUD_DELAY, unix.NUD_PROBE, unix.NUD_PERMANENT:
		default:
			continue
		}
		var ip netip.Addr
		var mac net.HardwareAddr
		err := decodeAttrs(m.Data[unix.SizeofNdMsg:], binary.NativeEndian, func(a *netlink.AttributeDecoder) {
			switch a.Type() {
			case unix.NDA_DST:
				ip, _ = netip.AddrFromSlice(a.Bytes())
			case unix.NDA_LLADDR:
				mac = a.Bytes()
			}
		})
		if err != nil {
			return nil, err
		}
		if !ip.IsGlobalUnicast() || !zone.prefix.Contains(ip) || routers[ip.String()] {
			continue
		}
		// Exclude the subnet address and directed broadcast, even on non-/24 LANs.
		addr := ip.As4()
		mask := ^uint32(0) >> zone.prefix.Bits()
		if host := binary.BigEndian.Uint32(addr[:]) & mask; host == 0 || host == mask {
			continue
		}
		if !validMAC(mac) {
			continue
		}
		if len(neighbors) >= 1024 {
			return nil, errors.New("too many LAN neighbors")
		}
		neighbors = append(neighbors, status.Neighbor{Zone: zone.name, IP: ip.String(), MAC: mac.String()})
	}
	return neighbors, nil
}
