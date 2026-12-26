package status

type System struct {
	CPU    *int   `json:"cpu"`
	Memory *int   `json:"memory"`
	Load   string `json:"load"`
}

// Neighbor is a cached IPv4 mapping, not evidence that a device is online.
type Neighbor struct {
	Zone string `json:"zone"`
	IP   string `json:"ip"`
	MAC  string `json:"mac"`
}
