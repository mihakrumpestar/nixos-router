package status

type DHCP struct {
	Enabled      bool          `json:"enabled"`
	Active       bool          `json:"active"`
	Reservations []Reservation `json:"reservations"`
	Leases       []Lease       `json:"leases"`
	Past         []PastLease   `json:"past"`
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

// PastLease keeps the original expiry separate from the actual end of the
// lease. A Kea deletion record may not include an end time.
type PastLease struct {
	Lease
	Reason string `json:"reason"`
	Ended  int64  `json:"ended"` // Unix seconds, or zero when unknown.
}
