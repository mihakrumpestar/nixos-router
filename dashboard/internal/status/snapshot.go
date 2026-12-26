// Package status defines the JSON contract between the privileged collector
// and the read-only dashboard. Neither process depends on the other's code.
package status

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
)

// Snapshot is one observation. Missing measurements are null, not zero
// traffic or a successfully read empty list.
type Snapshot struct {
	Node            string              `json:"node"`
	Mode            string              `json:"mode"`
	Timestamp       float64             `json:"timestamp"`
	Uptime          int64               `json:"uptime"`
	System          System              `json:"system"`
	Zones           map[string]Zone     `json:"zones"`
	Devices         map[string]Device   `json:"devices"`
	Reports         map[string]Report   `json:"reports,omitempty"`
	LANMACs         map[string]string   `json:"lanMACs,omitempty"`
	LANRates        map[string]PortRate `json:"lanRates,omitempty"`
	Neighbors       []Neighbor          `json:"neighbors"`
	FailureRounds   int                 `json:"failureRounds"`
	RecoverySeconds int                 `json:"recoverySeconds"`
	SelectorSeconds int                 `json:"selectorSeconds"`
	WANFresh        bool                `json:"wanFresh"`
	Preferred       *string             `json:"preferred"`
	Subnets         []netip.Prefix      `json:"subnets,omitempty"`
	Paths           []Path              `json:"paths"`
	Download        string              `json:"download"`
	Upload          string              `json:"upload"`
	History         []Sample            `json:"history"`
	DHCP            DHCP                `json:"dhcp"`
	DNS             DNS                 `json:"dns"`
	Firewall        Firewall            `json:"firewall"`
	Inspection      Inspection          `json:"inspection"`
}

// Publish atomically replaces the status file. There is one writer per node.
func Publish(path string, s *Snapshot) error {
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Read decodes a complete published snapshot.
func Read(path string) (Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, fmt.Errorf("decode snapshot: %w", err)
	}
	return s, nil
}
