package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func readAP(ctx context.Context, c *console, full bool) (status.Report, error) {
	// Use the same read-only status queries as the standalone Web Configurator.
	// Neither callers nor response data can supply commands.
	commands := []string{"show version", "show cpu status", "show mem status", "show system uptime",
		"show fqdn", "show mac", "show port status", "show interface _all ap"}
	if full {
		commands = append(commands, "show wireless-hal station info")
	}
	data, err := c.request(ctx, "/cgi-bin/zysh-cgi", url.Values{
		"filter": {"js2"}, "write": {"0"}, "cmd": append(commands, "show wireless-hal statistic"),
	})
	if err != nil {
		return status.Report{}, err
	}
	r, err := parseAP(data, full)
	if err != nil {
		return status.Report{}, err
	}
	// Never attach last poll's stations to a partial or expired response.
	ethernet, radio := false, false
	seen := map[string]bool{}
	for _, p := range r.Ports {
		if p.Name == "" || seen[p.Name] {
			return status.Report{}, errors.New("unexpected AP port")
		}
		seen[p.Name] = true
		if p.Uplink {
			ethernet = true
		} else {
			radio = true
		}
	}
	if r.MAC == "" || !ethernet || !radio {
		return status.Report{}, errors.New("incomplete AP status")
	}
	for _, client := range r.Clients {
		if !seen[client.Port] {
			return status.Report{}, errors.New("unknown AP station radio")
		}
	}
	return r, nil
}

// The appliance returns one assignment per line with single-quoted strings.
// Translate just the quoted strings for the JSON decoder. Never run device JS.
func apJSON(src string) []byte {
	var out bytes.Buffer
	quoted := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch {
		case ch == '\'':
			quoted = !quoted
			out.WriteByte('"')
		case quoted && ch == '\\' && i+1 < len(src):
			i++
			if src[i] != '\'' {
				out.WriteByte('\\')
			}
			out.WriteByte(src[i])
		case quoted && ch == '"':
			out.WriteString(`\"`)
		default:
			out.WriteByte(ch)
		}
	}
	return out.Bytes()
}

type record map[string]string

func parseAP(data []byte, full bool) (status.Report, error) {
	values := map[string]string{}
	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.HasPrefix(key, "var ") {
			values[strings.TrimSpace(key[4:])] = strings.TrimSuffix(strings.TrimSpace(value), ";")
		}
	}
	read := func(index string, target any) bool {
		return values["errno"+index] == "0" && json.Unmarshal(apJSON(values["zyshdata"+index]), target) == nil
	}
	first := func(index string) record {
		var rows []record
		if read(index, &rows) && len(rows) > 0 {
			return rows[0]
		}
		return nil
	}
	version := first("0")
	if version["_model"] != "NWA50AX PRO" {
		return status.Report{}, errors.New("unexpected AP status")
	}
	r := status.Report{Model: version["_model"], Firmware: version["_firmware_version"],
		CPU: percentage(first("1")["_CPU_utilization"]), Memory: percentage(first("2")["_memory_usage"]),
		Hostname: first("4")["_host_name"], Stats: map[string]string{}}
	if uptime := first("3")["_system_uptime"]; uptime != "" {
		r.Stats["Uptime"] = uptime
	}
	var addresses []struct {
		MACs []string `json:"_MAC_address"`
	}
	if read("5", &addresses) && len(addresses) > 0 && len(addresses[0].MACs) > 0 {
		r.MAC = macAddress(addresses[0].MACs[0])
	}
	var ports []record
	if read("6", &ports) {
		for _, p := range ports {
			mbps := speed(p["_Status"])
			r.Ports = append(r.Ports, status.Port{Name: p["_Port"], Label: "Ethernet", Uplink: true, Up: linkState(p["_Status"], mbps),
				SpeedMbps: mbps, VLANs: p["_PVID"], RXPackets: counter(p["_RxPkts"]), TXPackets: counter(p["_TxPkts"]),
				RXBytes: counter(p["_RxBytes"]), TXBytes: counter(p["_TxBytes"])})
		}
	}
	if v := first("7")["_VID"]; v != "" {
		r.Stats["Management VLAN"] = v
	}
	var stations []struct {
		Rows []record `json:"_index"`
	}
	bands := map[string]string{}
	radioIndex := "8"
	if full {
		radioIndex = "9"
		if !read("8", &stations) || len(stations) != 1 || stations[0].Rows == nil {
			return status.Report{}, errors.New("missing AP station table")
		}
		for _, s := range stations[0].Rows {
			mac := macAddress(s["_MAC"])
			if mac == "" || s["_Slot"] == "" {
				return status.Report{}, errors.New("invalid AP station")
			}
			bands[s["_Slot"]] = s["_Band"]
			client := status.Client{MAC: mac, Port: "Radio " + s["_Slot"]}
			if ip, err := netip.ParseAddr(s["_IPv4"]); err == nil && ip.Is4() && ip.IsGlobalUnicast() {
				client.IP = ip.String()
			}
			r.Clients = append(r.Clients, client)
		}
		r.Stats["Stations"] = strconv.Itoa(len(r.Clients))
	}
	var radios []struct {
		Rows []record `json:"_Slot"`
	}
	if read(radioIndex, &radios) && len(radios) > 0 {
		for _, p := range radios[0].Rows {
			slot := p["__name"]
			if slot == "" {
				return status.Report{}, errors.New("invalid AP radio")
			}
			port := status.Port{Name: "Radio " + slot, Label: bands[slot], Mode: "Wi-Fi",
				RXPackets: counter(p["_ReceivedPktCount"]), TXPackets: counter(p["_TransmittedPktCount"]),
				RXBytes: counter(p["_wlanReceivedByte"]), TXBytes: counter(p["_wlanTransmittedByte"]), Errors: counter(p["_FCSErrorCount"])}
			for _, client := range r.Clients {
				if client.Port == port.Name {
					port.MACs = append(port.MACs, client.MAC)
				}
			}
			r.Ports = append(r.Ports, port)
		}
	}
	return r, nil
}

func percentage(s string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(s, "%")))
	if err != nil || n < 0 || n > 100 {
		return nil
	}
	return &n
}
