package status

// Report is the versioned output of one device poll. Observed, Stale and Rates
// are added by the collector, never by a plugin.
type Report struct {
	Version  int                 `json:"version"`
	Hostname string              `json:"hostname,omitempty"`
	Model    string              `json:"model,omitempty"`
	Firmware string              `json:"firmware,omitempty"`
	MAC      string              `json:"mac,omitempty"`
	IP       string              `json:"ip,omitempty"`
	CPU      *int                `json:"cpu,omitempty"`
	Memory   *int                `json:"memory,omitempty"`
	Ports    []Port              `json:"ports,omitempty"`
	Clients  []Client            `json:"clients,omitempty"`
	Stats    map[string]string   `json:"stats,omitempty"`
	Observed int64               `json:"observed,omitempty"`
	Stale    bool                `json:"stale,omitempty"`
	Rates    map[string]PortRate `json:"rates,omitempty"`
}

// PortRate gives average bits per second over the observation interval.
// A nil direction is unmeasured, distinct from a measured zero.
type PortRate struct {
	RX      *float64 `json:"rx,omitempty"`
	TX      *float64 `json:"tx,omitempty"`
	Seconds float64  `json:"seconds"`
}

// MACs is the forwarding table for this port, not a list of direct peers.
// PeerMAC identifies a directly observed neighbor, for example via LLDP.
type Port struct {
	Name      string   `json:"name"`
	Label     string   `json:"label,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	VLANs     string   `json:"vlans,omitempty"`
	Up        *bool    `json:"up,omitempty"`
	SpeedMbps int      `json:"speedMbps,omitempty"`
	RXBytes   *uint64  `json:"rxBytes,omitempty"`
	TXBytes   *uint64  `json:"txBytes,omitempty"`
	RXPackets *uint64  `json:"rxPackets,omitempty"`
	TXPackets *uint64  `json:"txPackets,omitempty"`
	Errors    *uint64  `json:"errors,omitempty"`
	MACs      []string `json:"macs,omitempty"`
	PeerMAC   string   `json:"peerMac,omitempty"`
	Uplink    bool     `json:"uplink,omitempty"`
}

// Client is a direct client association, e.g. a station on a Wi-Fi radio.
type Client struct {
	MAC      string `json:"mac"`
	IP       string `json:"ip,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	Port     string `json:"port,omitempty"`
	VLAN     int    `json:"vlan,omitempty"`
}
