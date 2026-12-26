package status

// Zone describes a routed network. The gateway address is distinct from
// the permanent management address of each router on that network.
type Zone struct {
	Subnet     string            `json:"subnet"`
	Interface  string            `json:"interface"`
	VIP        string            `json:"vip"`
	VLAN       *int              `json:"vlan"`
	Addresses  map[string]string `json:"addresses"`
	Management bool              `json:"management"`
}

// Device is an inventory entry. No credentials or commands cross into the
// collector or dashboard.
type Device struct {
	Kind       string `json:"kind"`
	Zone       string `json:"zone"`
	Parent     string `json:"parent"`
	Port       string `json:"port"`
	IP         string `json:"ip"`
	MAC        string `json:"mac"`
	Label      string `json:"label"`
	Interval   int    `json:"interval,omitempty"`
	Management string `json:"management,omitempty"`
}
