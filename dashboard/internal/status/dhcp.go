package status

type DHCP struct {
	Enabled      bool          `json:"enabled"`
	Active       bool          `json:"active"`
	Reservations []Reservation `json:"reservations"`
	Leases       []Lease       `json:"leases"`
}

type Reservation struct {
	Hostname string `json:"hostname"`
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Zone     string `json:"zone"`
}

type Lease struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Hostname string `json:"hostname"`
	Expires  int64  `json:"expires"`
}
