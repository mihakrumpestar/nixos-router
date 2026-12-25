package status

type DNS struct {
	Active      bool     `json:"active"`
	Encrypted   bool     `json:"encrypted"`
	LocalDomain string   `json:"localDomain"`
	LocalZones  []string `json:"localZones"`
	Forwarders  []string `json:"forwarders"`
	Policies    []string `json:"policies"`
	Overrides   int      `json:"overrides"`
	Blocked     int      `json:"blocked"`
}

type Path struct {
	Name          string  `json:"name"`
	Interface     string  `json:"interface"`
	Gateway       string  `json:"gateway"`
	Priority      int     `json:"priority"`
	SQM           *SQM    `json:"sqm"`
	Healthy       *bool   `json:"healthy"`
	FailedRounds  *int    `json:"failedRounds"`
	StableSeconds *int    `json:"stableSeconds"`
	RXBytes       *uint64 `json:"rxBytes"`
	TXBytes       *uint64 `json:"txBytes"`
	Download      string  `json:"download"`
	Upload        string  `json:"upload"`
}

type SQM struct {
	DownloadKbit int   `json:"downloadKbit"`
	UploadKbit   int   `json:"uploadKbit"`
	Active       *bool `json:"active"`
}

type Firewall struct {
	Active        bool      `json:"active"`
	DeniedInput   *uint64   `json:"deniedInput"`
	DeniedForward *uint64   `json:"deniedForward"`
	Forwards      []Forward `json:"forwards"`
}

type Forward struct {
	Uplink          string `json:"uplink"`
	Zone            string `json:"zone"`
	Protocol        string `json:"protocol"`
	Port            int    `json:"port"`
	Destination     string `json:"destination"`
	DestinationPort int    `json:"destinationPort"`
}
