package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func checkReport(t *testing.T, got, want status.Report) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Errorf("got  %s\nwant %s", g, w)
	}
}

func row(cells ...string) string {
	return "<tr><td>" + strings.Join(cells, "</td><td>") + "</td></tr>"
}

func fixtureSession(t *testing.T, server *httptest.Server) *session {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(path, []byte("reader\r\nfake\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"lg-swtg124as", "192.0.2.2"}
	if server.TLS != nil {
		pin := fmt.Sprintf("%x", sha256.Sum256(server.Certificate().Raw))
		args = []string{"nwa50ax-pro", pin, "192.0.2.2"}
	}
	s, err := newSession(args, path)
	if err != nil {
		t.Fatal(err)
	}
	s.console.base = server.URL
	return s
}

func TestReadSwitchSession(t *testing.T) {
	pages := map[string]string{
		"GET /info.cgi": row("Device Model", " LG-SWTG124AS ") +
			row("Firmware Version", "<b>1.2</b>") + row("Hardware Version", "A1") +
			row("MAC Address", "02-00-00-00-00-AA"),
		"GET /port.cgi?page=stats": row("Port 1", "", "Link Up", "101", "2", "202", "3") +
			row("Port 2", "", "Link Up", "0", "0", "0", "0") +
			row("Port 10", "", "Link Down", "-", "-", "-", "-"),
		"GET /port.cgi": row("Port 1", "", "Auto", "2500MFull", "", "") +
			row("Port 2", "", "Auto", "1G/Full", "", "") +
			row("Port 10", "", "1G/Full", "Down", "", ""),
		"GET /vlan.cgi?page=static": row("10", "", "", "", "1-2, 10", "") +
			row("20", "", "", "1", "", "") + row("4095", "", "", "2", "", ""),
		"GET /trunk.cgi?page=group": row("LAG1", "LACP", "1-2", "", ""),
		"GET /mac.cgi?page=fwd_tbl": row("1", "02:00:00:00:00:BB", "10", "Dynamic", "1") +
			row("2", "02:00:00:00:00:CC", "10", "Static", "2") +
			`<input name="cmd" value="clear"><input id="next">`,
		"POST /mac.cgi?page=fwd_tbl": row("3", "02:00:00:00:00:bb", "20", "dynamic", "1") +
			row("4", "02:00:00:00:00:DD", "10", "dynamic", "2") +
			row("5", "02:00:00:00:00:EE", "10", "dynamic", "10") + `<input id="next" disabled>`,
	}
	var logins, polls, fdb, next, logouts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.RequestURI
		if key == "POST /login.cgi" {
			logins.Add(1)
			admin, err := r.Cookie("admin")
			if err != nil || admin.Value == "" || r.FormValue("Response") != admin.Value ||
				r.FormValue("username") != "reader" || r.FormValue("password") != "fake" {
				t.Error("invalid switch login")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test"})
			return
		}
		if cookie, err := r.Cookie("session"); err != nil || cookie.Value != "test" {
			t.Error("missing switch login")
		}
		if key == "GET /logout.cgi" {
			logouts.Add(1)
			return
		}
		page, ok := pages[key]
		if !ok || (r.Method == "POST" && (r.ParseForm() != nil || r.PostForm.Encode() != "cmd=nextpage")) {
			t.Errorf("unexpected switch command: %s", key)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch key {
		case "GET /info.cgi":
			if polls.Add(1) == 5 {
				page = strings.Replace(page, "-AA", "-FF", 1)
			}
		case "GET /port.cgi?page=stats":
			if n := polls.Load(); n == 2 || n == 3 {
				page = row("Port 2", "", "Link Down", "-", "-", "-", "-") +
					row("Port 1", "", "Link Up", "102", "0", "203", "0") +
					row("Port 10", "", "Link Down", "-", "-", "-", "-")
			}
		case "GET /mac.cgi?page=fwd_tbl":
			fdb.Add(1)
			if polls.Load() == 3 {
				page = strings.Replace(page, ":BB", ":CC", 1)
			}
		case "POST /mac.cgi?page=fwd_tbl":
			next.Add(1)
			if polls.Load() == 3 {
				page = strings.Replace(page, ":bb", ":cc", 1)
			}
		}
		fmt.Fprintf(w, "<table>%s</table>", page)
	}))
	defer s.Close()
	device := fixtureSession(t, s)
	got, err := device.poll(t.Context(), false) // Even an initial fast request needs a full sample.
	if err != nil {
		t.Fatal(err)
	}
	checkReport(t, got, status.Report{
		Version: 1, IP: "192.0.2.2",
		Model: "LG-SWTG124AS", Firmware: "1.2", MAC: "02:00:00:00:00:aa", Stats: map[string]string{"Hardware": "A1"},
		Ports: []status.Port{
			{Name: "1", Up: new(true), SpeedMbps: 2500, Label: "LAG1 LACP", Mode: "Tagged", VLANs: "10 untagged, 20 tagged",
				TXPackets: new(uint64(101)), RXPackets: new(uint64(202)), Errors: new(uint64(5)), MACs: []string{"02:00:00:00:00:bb"}},
			{Name: "2", Up: new(true), SpeedMbps: 1000, Label: "LAG1 LACP", Mode: "Untagged", VLANs: "10 untagged",
				TXPackets: new(uint64(0)), RXPackets: new(uint64(0)), Errors: new(uint64(0)), MACs: []string{"02:00:00:00:00:dd"}},
			{Name: "10", Up: new(false), Mode: "Untagged", VLANs: "10 untagged"},
		},
	})
	fast, err := device.poll(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if fdb.Load() != 1 || next.Load() != 1 || len(fast.Ports[0].MACs) != 0 ||
		!reflect.DeepEqual(fast.Ports[1].MACs, got.Ports[0].MACs) || *fast.Ports[1].TXPackets != 102 ||
		fast.Ports[1].VLANs != got.Ports[0].VLANs || fast.Ports[1].Label != got.Ports[0].Label {
		t.Fatalf("bad fast switch report: %+v", fast)
	}
	for _, full := range []bool{true, false} {
		r, err := device.poll(t.Context(), full)
		if err != nil {
			t.Fatal(err)
		}
		p1, p2 := r.Ports[0], r.Ports[1]
		if full {
			p1, p2 = p2, p1
		}
		if !reflect.DeepEqual(p1.MACs, []string{"02:00:00:00:00:cc"}) || len(p2.MACs) != 0 {
			t.Fatalf("stale forwarding table: %+v", r)
		}
	}
	if _, err := device.poll(t.Context(), false); err == nil {
		t.Error("reused forwarding table across device change")
	}
	device.close()
	if logins.Load() != 1 || polls.Load() != 5 || fdb.Load() != 2 || next.Load() != 2 || logouts.Load() != 1 {
		t.Error("unexpected switch session request counts")
	}
}

func TestReadSwitchRejectsOtherModel(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/info.cgi" {
			t.Errorf("continued after model mismatch: %s %s", r.Method, r.RequestURI)
		}
		fmt.Fprint(w, "<table>", row("Device Model", "Other"), row("MAC Address", "02:00:00:00:00:01"), "</table>")
	}))
	defer s.Close()
	if _, err := readSwitch(t.Context(), newConsole(s.URL, ""), true); err == nil {
		t.Fatal("accepted other switch model")
	}
}

func TestSessionCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logins, logouts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.RequestURI {
		case "POST /login.cgi":
			logins.Add(1)
		case "GET /info.cgi":
			cancel()
			<-r.Context().Done()
		case "GET /logout.cgi":
			logouts.Add(1)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.RequestURI)
		}
	}))
	defer server.Close()
	device := fixtureSession(t, server)
	if _, err := device.poll(ctx, true); !errors.Is(err, context.Canceled) {
		t.Errorf("poll cancellation: %v", err)
	}
	device.close()
	device.close()
	if logins.Load() != 1 || logouts.Load() != 1 {
		t.Error("expected one login and one independent logout after cancellation")
	}
}

func TestSessionFailedLogin(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "POST" || r.RequestURI != "/login.cgi" {
			t.Error("continued after failed login")
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	device := fixtureSession(t, server)
	if _, err := device.poll(t.Context(), true); err == nil {
		t.Error("accepted failed login")
	}
	device.close()
	if requests.Load() != 1 {
		t.Error("unexpected login retry or logout")
	}
}

const apVersion = `var errno0 = 0;
var zyshdata0 = [{'_model':'NWA50AX PRO','_firmware_version':'7.1'}];
`

func TestAPReportSession(t *testing.T) {
	const base = apVersion + `var errno1=0;
var zyshdata1=[{'_CPU_utilization':'0%'}];
var errno2=0;
var zyshdata2=[{'_memory_usage':'0'}];
var errno3=0;
var zyshdata3=[{'_system_uptime':'2 days'}];
var errno4=0;
var zyshdata4=[{'_host_name':'Lab\'s "AP"'}];
var errno5=0;
var zyshdata5=[{'_MAC_address':['02:00:00:00:00:AA']}];
var errno6=0;
var zyshdata6=[{'_Port':'lan1','_Status':'2500M/Full','_PVID':'10','_RxPkts':'1','_TxPkts':'2','_RxBytes':'100','_TxBytes':'200'}];
var errno7=0;
var zyshdata7=[{'_VID':'10'}];
`
	const stations = `var errno8=0;
var zyshdata8=[{'_index':[{'_MAC':'02:00:00:00:00:BB','_IPv4':'192.0.2.1','_Slot':'2','_Band':'5 GHz','_SSID':'Lab\'s "WiFi"'}]}];
`
	const radio = `var errno9=0;
var zyshdata9=[{'_Slot':[{'__name':'2','_ReceivedPktCount':'3','_TransmittedPktCount':'4','_wlanReceivedByte':'300','_wlanTransmittedByte':'400','_FCSErrorCount':'0'}]}];
zyshdata0[0]._firmware_version = 'executed';
`
	var logins, polls, logouts atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/" {
			if cookie, err := r.Cookie("session"); err != nil || cookie.Value != "test" {
				t.Error("missing AP login")
			}
		}
		switch r.Method + " " + r.RequestURI {
		case "GET /":
			fmt.Fprint(w, `<input name="CSRFToken" value="test">`)
		case "POST /":
			logins.Add(1)
			if r.FormValue("username") != "reader" || r.FormValue("pwd") != "fake" || r.FormValue("CSRFToken") != "test" {
				t.Error("missing login fields")
			}
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "test"})
			http.Redirect(w, r, "/ext-js/web-pages/index/index.html", http.StatusFound)
		case "GET /ext-js/web-pages/index/index.html":
		case "GET /setuser.cgi?perform=logout":
			logouts.Add(1)
		case "POST /cgi-bin/zysh-cgi":
			want := url.Values{"filter": {"js2"}, "write": {"0"}, "cmd": {
				"show version", "show cpu status", "show mem status", "show system uptime", "show fqdn", "show mac",
				"show port status", "show interface _all ap",
			}}
			data := base
			switch polls.Add(1) {
			case 1, 3:
				want.Add("cmd", "show wireless-hal station info")
				if polls.Load() == 1 {
					data += stations
				} else {
					data += "var errno8=0;\nvar zyshdata8=[{'_index':[]}];\n"
				}
				data += radio
			case 2:
				data = strings.Replace(base, "'100'", "'120'", 1) +
					strings.NewReplacer("errno9", "errno8", "zyshdata9", "zyshdata8", "'400'", "'490'").Replace(radio)
			case 4:
				// An expired session returning only part of the response.
				data += "var errno8=1;\n"
			}
			want.Add("cmd", "show wireless-hal statistic")
			if r.ParseForm() != nil || !reflect.DeepEqual(r.PostForm, want) {
				t.Error("unexpected status commands")
			}
			fmt.Fprint(w, data)
		default:
			t.Errorf("unexpected AP request: %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer s.Close()
	device := fixtureSession(t, s)
	got, err := device.poll(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	checkReport(t, got, status.Report{
		Version: 1, IP: "192.0.2.2",
		Model: "NWA50AX PRO", Firmware: "7.1", MAC: "02:00:00:00:00:aa", Hostname: `Lab's "AP"`, CPU: new(0), Memory: new(0),
		Stats:   map[string]string{"Uptime": "2 days", "Management VLAN": "10", "Stations": "1"},
		Clients: []status.Client{{MAC: "02:00:00:00:00:bb", IP: "192.0.2.1", Port: "Radio 2"}},
		Ports: []status.Port{
			{Name: "lan1", Label: "Ethernet", Uplink: true, Up: new(true), SpeedMbps: 2500, VLANs: "10",
				RXPackets: new(uint64(1)), TXPackets: new(uint64(2)), RXBytes: new(uint64(100)), TXBytes: new(uint64(200))},
			{Name: "Radio 2", Label: "5 GHz", Mode: "Wi-Fi", MACs: []string{"02:00:00:00:00:bb"},
				RXPackets: new(uint64(3)), TXPackets: new(uint64(4)), RXBytes: new(uint64(300)), TXBytes: new(uint64(400)), Errors: new(uint64(0))},
		},
	})
	fast, err := device.poll(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	got.Ports[0].RXBytes = new(uint64(120))
	got.Ports[1].TXBytes = new(uint64(490))
	checkReport(t, fast, got)
	refreshed, err := device.poll(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(refreshed.Clients) != 0 || refreshed.Stats["Stations"] != "0" ||
		len(refreshed.Ports[1].MACs) != 0 || refreshed.Ports[1].Label != "" {
		t.Error("did not clear departed stations")
	}
	if _, err := device.poll(t.Context(), false); err == nil {
		t.Error("accepted incomplete fast AP status")
	}
	device.close()
	if logins.Load() != 1 || polls.Load() != 4 || logouts.Load() != 1 {
		t.Error("unexpected AP session request counts")
	}
	pin := fmt.Sprintf("%x", sha256.Sum256(s.Certificate().Raw))
	for _, wrong := range []string{"", strings.Repeat("0", 64), pin[:63]} {
		if _, err := newConsole(s.URL, wrong).request(t.Context(), "/", nil); err == nil {
			t.Errorf("accepted incorrect certificate pin %q", wrong)
		}
	}
}

func TestParseAPInvalidData(t *testing.T) {
	for _, data := range []string{"", "var errno0=0;\nvar zyshdata0=[];", "var errno0=0;\nvar zyshdata0=[{",
		"var errno0=0;\nvar zyshdata0=(()=>[{'_model':'NWA50AX PRO'}])();", strings.Replace(apVersion, "PRO", "Other", 1)} {
		if _, err := parseAP([]byte(data), false); err == nil {
			t.Errorf("accepted invalid version data %q", data)
		}
	}
	for _, table := range []string{"[]", "[{}]", "[{'_index':null}]", "[{'_index':[{}]}]"} {
		if _, err := parseAP([]byte(apVersion+"var errno8=0;\nvar zyshdata8="+table+";"), true); err == nil {
			t.Errorf("accepted invalid station table %q", table)
		}
	}
	got, err := parseAP([]byte(apVersion+`var errno1=0;
var zyshdata1=[{'_CPU_utilization':'101%'}];
var errno2=1;
var zyshdata2=[{'_memory_usage':'42%'}];
var errno6=0;
var zyshdata6=[{
var errno8=0;
var zyshdata8=[{'_index':[]}];
var errno9=0;
var zyshdata9=[];
`), true)
	if err != nil {
		t.Fatal(err)
	}
	checkReport(t, got, status.Report{Model: "NWA50AX PRO", Firmware: "7.1", Stats: map[string]string{"Stations": "0"}})
}

func TestRejectCrossOriginRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("followed cross-origin redirect")
	}))
	defer other.Close()
	for _, location := range []string{other.URL + "/ext-js/web-pages/index/index.html", "/unexpected"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.RequestURI != "/" {
				t.Errorf("unexpected request after redirect to %s: %s %s", location, r.Method, r.RequestURI)
				return
			}
			http.Redirect(w, r, location, http.StatusFound)
		}))
		_, err := newConsole(s.URL, "").request(t.Context(), "/", url.Values{"username": {"reader"}, "pwd": {"fake"}})
		s.Close()
		if err == nil {
			t.Errorf("accepted login redirect to %s", location)
		}
	}
}
