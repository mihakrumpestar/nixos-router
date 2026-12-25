package status

type Inspection struct {
	Active bool    `json:"active"`
	Mode   string  `json:"mode"`
	Alerts []Alert `json:"alerts"`
}

type Alert struct {
	Timestamp   string `json:"timestamp"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Signature   string `json:"signature"`
	Action      string `json:"action"`
	Severity    int    `json:"severity"`
}
