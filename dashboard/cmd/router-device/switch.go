package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func macAddress(s string) string {
	m, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(m) != 6 || m[0]&1 != 0 || [6]byte(m) == [6]byte{} {
		return ""
	}
	return m.String()
}

func counter(s string) *uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func speed(s string) int {
	n, _, _ := strings.Cut(s, "/")
	n = strings.TrimSuffix(strings.TrimSuffix(n, "Full"), "Half")
	scale := 1
	if strings.HasSuffix(n, "G") {
		scale = 1000
	}
	mbps, err := strconv.Atoi(strings.TrimRight(n, "MG"))
	if err != nil || mbps <= 0 || mbps > 1000000/scale {
		return 0
	}
	return mbps * scale
}

func linkState(s string, mbps int) *bool {
	switch strings.ToLower(s) {
	case "link up", "up":
		return new(true)
	case "link down", "down":
		return new(false)
	}
	if mbps > 0 {
		return new(true)
	}
	return nil
}

type table [][]string

func readSwitch(ctx context.Context, c *console, full bool) (status.Report, error) {
	var r status.Report
	info, _, err := c.table(ctx, "/info.cgi", nil)
	if err != nil {
		return r, err
	}
	for _, row := range info {
		if len(row) != 2 {
			continue
		}
		switch row[0] {
		case "Device Model":
			r.Model = row[1]
		case "Firmware Version":
			r.Firmware = row[1]
		case "MAC Address":
			r.MAC = macAddress(row[1])
		case "Hardware Version":
			r.Stats = map[string]string{"Hardware": row[1]}
		}
	}
	if r.Model != "LG-SWTG124AS" || r.MAC == "" {
		return r, errors.New("unexpected switch information")
	}
	stats, _, err := c.table(ctx, "/port.cgi?page=stats", nil)
	if err != nil {
		return r, err
	}
	for _, row := range stats {
		if len(row) != 7 || !strings.HasPrefix(row[0], "Port ") {
			continue
		}
		port := status.Port{Name: strings.TrimPrefix(row[0], "Port "), Up: linkState(row[2], 0), TXPackets: counter(row[3]), RXPackets: counter(row[5])}
		if tx, rx := counter(row[4]), counter(row[6]); tx != nil && rx != nil {
			sum := *tx + *rx
			port.Errors = &sum
		}
		r.Ports = append(r.Ports, port)
	}
	if len(r.Ports) == 0 {
		return r, errors.New("no switch ports")
	}
	ports := map[string]*status.Port{}
	for i := range r.Ports {
		p := &r.Ports[i]
		if p.Name == "" || ports[p.Name] != nil || p.Up == nil {
			return r, errors.New("unexpected switch port")
		}
		ports[p.Name] = p
	}
	links, _, err := c.table(ctx, "/port.cgi", nil)
	if err != nil {
		return r, err
	}
	for _, row := range links {
		if len(row) == 6 {
			if p := ports[strings.TrimPrefix(row[0], "Port ")]; p != nil {
				p.SpeedMbps = speed(row[3])
			}
		}
	}
	vlans, _, err := c.table(ctx, "/vlan.cgi?page=static", nil)
	if err != nil {
		return r, err
	}
	for _, row := range vlans {
		if len(row) != 6 {
			continue
		}
		id, _ := strconv.Atoi(row[0])
		if id < 1 || id > 4094 {
			continue
		}
		for name, p := range ports {
			var tag string
			switch {
			case portIn(name, row[3]):
				tag = "tagged"
				p.Mode = "Tagged"
			case portIn(name, row[4]):
				tag = "untagged"
				if p.Mode == "" {
					p.Mode = "Untagged"
				}
			default:
				continue
			}
			// A long VLAN list must not invalidate the entire device report.
			if len(p.VLANs) > 490 {
				if !strings.HasSuffix(p.VLANs, "…") {
					p.VLANs += ", …"
				}
				continue
			}
			if p.VLANs != "" {
				p.VLANs += ", "
			}
			p.VLANs += strconv.Itoa(id) + " " + tag
		}
	}
	// This UI calls link aggregation "Trunk". It is distinct from 802.1Q.
	groups, _, err := c.table(ctx, "/trunk.cgi?page=group", nil)
	if err != nil {
		return r, err
	}
	for _, row := range groups {
		if len(row) != 5 {
			continue
		}
		for name, p := range ports {
			if portIn(name, row[2]) {
				p.Label = strings.TrimSpace(row[0] + " " + row[1])
			}
		}
	}
	if !full {
		return r, nil
	}
	var next url.Values
	for page := 0; page < 64; page++ {
		fdb, more, err := c.table(ctx, "/mac.cgi?page=fwd_tbl", next)
		if err != nil {
			return r, err
		}
		for _, row := range fdb {
			if len(row) != 5 || !strings.EqualFold(row[3], "dynamic") {
				continue
			}
			p := ports[row[4]]
			if mac := macAddress(row[1]); p != nil && *p.Up && mac != "" && !slices.Contains(p.MACs, mac) {
				p.MACs = append(p.MACs, mac)
			}
		}
		if !more {
			return r, nil
		}
		// Never submit the form's default command, which clears the FDB.
		next = url.Values{"cmd": {"nextpage"}}
	}
	return r, errors.New("too many forwarding-table pages")
}

func portIn(name, list string) bool {
	n, err := strconv.Atoi(name)
	if err != nil || n < 1 {
		return false
	}
	for _, item := range strings.Split(list, ",") {
		left, right, span := strings.Cut(strings.TrimSpace(item), "-")
		if !span && left == name {
			return true
		}
		start, _ := strconv.Atoi(left)
		end, _ := strconv.Atoi(right)
		if start > 0 && start <= n && n <= end {
			return true
		}
	}
	return false
}

func (c *console) table(ctx context.Context, path string, form url.Values) (table, bool, error) {
	data, err := c.request(ctx, path, form)
	if err != nil {
		return nil, false, err
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, false, err
	}
	var result table
	more := false
	for n := range doc.Descendants() {
		if n.Data == "input" && strings.EqualFold(attr(n, "type"), "password") {
			return nil, false, errors.New("unexpected switch login form")
		}
		if n.Data == "input" && attr(n, "id") == "next" {
			more = !slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "disabled" })
		}
		if n.Data != "tr" {
			continue
		}
		var row []string
		for cell := n.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Data != "td" && cell.Data != "th" {
				continue
			}
			var text strings.Builder
			for child := range cell.Descendants() {
				if child.Type == html.TextNode {
					text.WriteString(child.Data)
				}
			}
			row = append(row, strings.Join(strings.Fields(text.String()), " "))
		}
		if len(row) > 0 {
			result = append(result, row)
		}
	}
	if len(result) == 0 {
		return nil, false, errors.New("missing switch table")
	}
	return result, more, nil
}
