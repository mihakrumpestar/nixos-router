package collector

import (
	"encoding/json"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestWANExpiry(t *testing.T) {
	var c collector
	c.SelectorSeconds = 10
	c.Paths = []status.Path{{Name: "cable"}}
	var p probes
	if err := json.Unmarshal([]byte(`{"sampleTime":100,"preferred":"cable","paths":{"cable":{"healthy":true,"failedRounds":0,"stableSeconds":60}}}`), &p); err != nil {
		t.Fatal(err)
	}
	c.updateWAN(p, true, 799)
	if !c.WANFresh || c.Preferred == nil || *c.Preferred != "cable" || !*c.Paths[0].Healthy {
		t.Fatal("valid selection not published")
	}
	c.updateWAN(p, true, 800)
	if c.WANFresh || c.Preferred != nil || c.Paths[0].Healthy != nil || c.Paths[0].StableSeconds != nil {
		t.Fatal("stale selection leaked")
	}
	c.updateWAN(p, false, 101)
	if c.WANFresh {
		t.Fatal("controller offline")
	}
}

func TestMissingObservations(t *testing.T) {
	const config = `{
		"lanInterfaces": ["lan0", "lan1"],
		"paths": [
			{"name": "plain"},
			{"name": "shaped", "interface": "wan0", "sqm": {"uploadKbit": 800, "downloadKbit": 1600}}
		]
	}`
	var c collector
	if err := json.Unmarshal([]byte(config), &c); err != nil {
		t.Fatal(err)
	}
	c.updateCounters(map[string]counter{"plain_rx": {}, "denied_input": {Packets: 7, Bytes: 420}})
	if c.Paths[0].RXBytes == nil || *c.Paths[0].RXBytes != 0 || c.Paths[0].TXBytes != nil || *c.Firewall.DeniedInput != 7 {
		t.Fatal("missing counters are not zero")
	}
	q := []queue{{"wan0", 0x10001, 100000, false}, {"lan0", 0x10001, 200000, true}, {"lan1", 0x10001, 200000, true}}
	sqm := c.Paths[1].SQM
	c.updateQueues(q)
	if !*sqm.Active {
		t.Fatal("CAKE should be active")
	}
	c.updateQueues(q[:2])
	if *sqm.Active {
		t.Fatal("missing LAN queue")
	}
	c.updateQueues(nil)
	if sqm.Active != nil {
		t.Fatal("unknown CAKE state marked inactive")
	}
}
