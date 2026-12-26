// Package collector samples router state and publishes dashboard snapshots.
package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

type collector struct {
	status.Snapshot
	LANInterfaces []string `json:"lanInterfaces"`
	leases        leaseReader
	alerts        alertReader
	reportFiles   map[string]*reportFile
	history       history
	lastCPU       *cpuTicks
	lastLinks     time.Time
	linkStats     map[string]linkStats
}

// Run reads the configuration once and publishes a snapshot every second.
// If collection stalls for five seconds, onTimeout must terminate the process.
func Run(configPath, snapshotPath string, onTimeout func()) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read collector config: %w", err)
	}
	var c collector
	if err := json.Unmarshal(data, &c); err != nil {
		return fmt.Errorf("decode collector config %q: %w", configPath, err)
	}

	const timeout = 5 * time.Second
	watchdog := time.AfterFunc(timeout, onTimeout)
	defer watchdog.Stop()
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("connect to system bus: %w", err)
	}
	defer bus.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := c.sample(bus); err != nil {
			return err
		}
		if err := status.Publish(snapshotPath, &c.Snapshot); err != nil {
			return fmt.Errorf("publish snapshot: %w", err)
		}
		watchdog.Reset(timeout)
		<-ticker.C
	}
}

// One bounded D-Bus round trip replaces a systemctl invocation per service.
func activeUnits(bus *dbus.Conn) (map[string]bool, error) {
	names := []string{"router-wan.service", "kea-dhcp4-server.service", "unbound.service", "nftables.service", "suricata.service"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var units []struct {
		Name, Description, LoadState, ActiveState, SubState, Following string
		Path                                                           dbus.ObjectPath
		Job                                                            uint32
		JobType                                                        string
		JobPath                                                        dbus.ObjectPath
	}
	obj := bus.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	if err := obj.CallWithContext(ctx, "org.freedesktop.systemd1.Manager.ListUnitsByNames", 0, names).Store(&units); err != nil {
		return nil, err
	}
	active := make(map[string]bool, len(units))
	for _, u := range units {
		active[u.Name] = u.ActiveState == "active" || u.ActiveState == "reloading"
	}
	return active, nil
}

type probes struct {
	SampleTime int64
	Preferred  *string
	Paths      map[string]struct {
		Healthy                     *bool
		FailedRounds, StableSeconds *int
	}
}

func readProbes() probes {
	f, err := os.Open("/run/router-wan/status.json")
	if err != nil {
		return probes{}
	}
	defer f.Close()
	var p probes
	if err := json.NewDecoder(io.LimitReader(f, 65536)).Decode(&p); err != nil {
		return probes{}
	}
	return p
}

func (c *collector) updateWAN(p probes, active bool, ticks int64) {
	// Match wan.sh's CLOCK_BOOTTIME centiseconds and selector expiry margin.
	c.WANFresh = active && p.Paths != nil && p.SampleTime > 0 &&
		ticks >= p.SampleTime && ticks-p.SampleTime < int64(c.SelectorSeconds-3)*100
	c.Preferred = nil
	if !c.WANFresh {
		p = probes{}
	}
	for i := range c.Paths {
		path := &c.Paths[i]
		if p.Preferred != nil && path.Name == *p.Preferred {
			c.Preferred = p.Preferred
		}
		probe := p.Paths[path.Name]
		path.Healthy, path.FailedRounds, path.StableSeconds = probe.Healthy, probe.FailedRounds, probe.StableSeconds
	}
}

func (c *collector) updateCounters(counters map[string]counter) {
	value := func(name string, bytes bool) *uint64 {
		count, ok := counters[name]
		if !ok {
			return nil
		}
		if bytes {
			return &count.Bytes
		}
		return &count.Packets
	}
	c.Firewall.DeniedInput = value("denied_input", false)
	c.Firewall.DeniedForward = value("denied_forward", false)
	for i := range c.Paths {
		p := &c.Paths[i]
		p.RXBytes, p.TXBytes = value(p.Name+"_rx", true), value(p.Name+"_tx", true)
	}
}

func (c *collector) updateQueues(queues []queue) {
	// _sqm.nix assigns 1:1 through 1:f to shaped paths in priority order.
	parent := uint32(1 << 16)
	for _, p := range c.Paths {
		if p.SQM == nil {
			continue
		}
		parent++
		p.SQM.Active = nil
		if queues == nil {
			continue
		}
		match := func(dev string, kbit int, ingress bool) bool {
			return slices.Contains(queues, queue{Interface: dev, Parent: parent, Bandwidth: uint64(kbit) * 125, Ingress: ingress})
		}
		active := match(p.Interface, p.SQM.UploadKbit, false)
		for _, dev := range c.LANInterfaces {
			active = active && match(dev, p.SQM.DownloadKbit, true)
		}
		p.SQM.Active = &active
	}
}

func (c *collector) sample(bus *dbus.Conn) error {
	active, err := activeUnits(bus)
	if err != nil {
		return fmt.Errorf("query systemd: %w", err)
	}
	c.DHCP.Active = c.DHCP.Enabled && active["kea-dhcp4-server.service"]
	c.DNS.Active = active["unbound.service"]
	c.Firewall.Active = active["nftables.service"]
	c.Inspection.Active = c.Inspection.Mode != "off" && active["suricata.service"]
	probe := readProbes()
	var uptime unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &uptime); err != nil {
		return fmt.Errorf("read system uptime: %w", err)
	}
	c.Uptime = uptime.Sec
	c.System = status.System{
		CPU:    c.cpuUsage(readProc("/proc/stat")),
		Memory: memoryUsage(readProc("/proc/meminfo")),
		Load:   loadAverage(readProc("/proc/loadavg")),
	}
	c.updateWAN(probe, active["router-wan.service"], uptime.Nano()/1e7)
	counters, err := readCounters()
	if err != nil {
		counters = nil
	}
	c.Timestamp = float64(time.Now().UnixMilli()) / 1000
	c.updateCounters(counters)
	c.history.update(&c.Snapshot)
	var queues []queue
	links, err := readLinks(c.Zones)
	c.updateLAN(time.Now(), links.stats)
	c.Neighbors, c.LANMACs = nil, links.macs
	if err == nil {
		queues, _ = readQueues(links.names)
		c.Neighbors, _ = readNeighbors(links.names, c.Zones)
	}
	c.updateQueues(queues)
	c.updateReports("/run", int64(c.Timestamp))
	// A missing observation is distinct from a successful empty read.
	if c.DHCP.Enabled {
		c.DHCP.Leases, c.DHCP.Past, _ = c.leases.read("/var/lib/kea/dhcp4.leases", int64(c.Timestamp))
	}
	if c.Inspection.Mode != "off" {
		c.Inspection.Alerts, _ = c.alerts.read("/var/log/suricata/eve.json")
	}
	return nil
}
