package web

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestViewerDemand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RUNTIME_DIRECTORY", dir)
	active := filepath.Join(dir, "active")
	if err := os.WriteFile(active, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d := newServer(filepath.Join(t.TempDir(), "status.json"))
	s := sampleNetwork(t)
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	handler := d.handler()
	idle := func() {
		t.Helper()
		if _, err := os.Stat(active); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no viewer demand, stat error: %v", err)
		}
	}
	flag := func() os.FileInfo {
		t.Helper()
		info, err := os.Stat(active)
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			t.Fatalf("expected empty regular demand file: %v, %v", info, err)
		}
		return info
	}
	idle() // Startup removed the orphaned marker.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, path := range []string{"/", "/status.json", "/style.css", "/live.js", "/events"} {
		method := http.MethodGet
		if path == "/events" {
			method = http.MethodHead
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, nil))
		if w.Code != http.StatusOK || ctx.Err() != nil {
			t.Fatalf("%s %s: %d, %v", method, path, w.Code, ctx.Err())
		}
		idle()
	}

	// Synchronize on the first event and handler return, not polling delays.
	watch := func(parent context.Context) <-chan struct{} {
		t.Helper()
		ready, done := make(chan struct{}), make(chan struct{})
		w := &eventRecorder{ResponseRecorder: httptest.NewRecorder(), afterWrite: func() { close(ready) }}
		req := httptest.NewRequestWithContext(parent, "GET", "/events", nil)
		go func() {
			defer close(done)
			handler.ServeHTTP(w, req)
		}()
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("no initial event")
		}
		return done
	}
	first, leave := context.WithCancel(ctx)
	defer leave()
	one := watch(first)
	initial := flag()
	// Pin the old inode so the filesystem cannot reuse its number.
	old, err := os.Open(active)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	group, disconnect := context.WithCancel(ctx)
	defer disconnect()
	two, three := watch(group), watch(group)
	leave()
	<-one
	if !os.SameFile(initial, flag()) {
		t.Fatal("overlapping viewers replaced the shared marker")
	}
	disconnect()
	<-two
	<-three
	idle()
	last := watch(ctx)
	if os.SameFile(initial, flag()) {
		t.Fatal("reconnect reused the previous marker")
	}
	cancel()
	<-last
	idle()
}

func TestDemandUnavailableStillStreams(t *testing.T) {
	s := sampleNetwork(t)
	path := filepath.Join(t.TempDir(), "status.json")
	if err := status.Publish(path, &s); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		t.Setenv("RUNTIME_DIRECTORY", dir)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		w := &eventRecorder{ResponseRecorder: httptest.NewRecorder(), afterWrite: cancel}
		newServer(path).handler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/events", nil))
		cancel()
		if !bytes.HasPrefix(w.Body.Bytes(), []byte("data: ")) {
			t.Fatalf("no event with runtime directory %q", dir)
		}
	}
}

func TestCompressedConsoleUpdates(t *testing.T) {
	d := server{path: filepath.Join(t.TempDir(), "status.json")}
	s := sampleNetwork(t)
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	httpd := httptest.NewServer(d.handler())
	defer httpd.Close()
	client := httpd.Client()
	client.Timeout = 5 * time.Second
	req, err := http.NewRequest(http.MethodGet, httpd.URL+"/events?window=5m", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "br, gzip;q=0")
	if acceptsGzip(req) {
		t.Fatal("ignored gzip opt-out")
	}
	req.Header.Set("Accept-Encoding", "br, gzip, deflate")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("bad stream headers: %v", resp.Header)
	}
	z, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	reader := bufio.NewReader(z)
	// Each event must be readable without waiting for the next snapshot
	// or the end of the stream.
	check := func() {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		want, err := newView(s).event(windowFor("5m"))
		if err != nil || line != "data: "+string(want)+"\n" {
			t.Fatalf("wrong compressed update at %v: %v", s.Timestamp, err)
		}
		if blank, err := reader.ReadString('\n'); err != nil || blank != "\n" {
			t.Fatal("missing event boundary")
		}
	}
	check()
	s.Timestamp++
	delete(s.Devices, "office")
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestDashboard(t *testing.T) {
	d := server{path: filepath.Join(t.TempDir(), "status.json")}
	handler := d.handler()
	get := func(url string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != code {
			t.Fatalf("%s: got %d, want %d", url, w.Code, code)
		}
		return w.Body.String()
	}
	get("/", 200)
	get("/status.json", 404)
	get("/collector.go", 404)
	get("/templates/index.html", 404)
	get("/style.css", 200)
	get("/live.js", 200)
	if err := os.WriteFile(d.path, []byte("{"), 0o640); err != nil {
		t.Fatal(err)
	}
	get("/", 503)
	s := status.Snapshot{Node: "test-router", Timestamp: 100, DHCP: status.DHCP{
		Enabled:      true,
		Reservations: []status.Reservation{{IP: "192.0.2.1", MAC: "aa:bb:cc:dd:ee:ff", Hostname: "printer"}},
		Leases:       []status.Lease{{IP: "192.0.2.1", MAC: "AA:BB:CC:DD:EE:FF", Expires: 120}},
	}}
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	page := get("/", 200)
	if !strings.Contains(page, ">Static</td>") || !strings.Contains(page, ">Leased</td>") || strings.Count(page, ">printer</td>") != 2 {
		t.Fatal("case-insensitive reservation match or hostname fallback missing from page")
	}
	s.Timestamp++
	s.DHCP.Past = []status.PastLease{{Lease: s.DHCP.Leases[0], Reason: "Reassigned"}}
	s.DHCP.Leases[0].MAC = "AA:BB:CC:DD:EE:00"
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	for _, window := range windows {
		// Read one event through the HTTP handler. Cancel after the first
		// write rather than sleeping until the next polling interval.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		w := &eventRecorder{ResponseRecorder: httptest.NewRecorder(), afterWrite: cancel}
		handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/events?window="+window.ID, nil))
		cancel()
		if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || !w.Flushed {
			t.Fatalf("unexpected stream response: %d %v", w.Code, w.Header())
		}
		data, ok := bytes.CutPrefix(w.Body.Bytes(), []byte("data: "))
		data, end := bytes.CutSuffix(data, []byte("\n\n"))
		if !ok || !end || bytes.ContainsRune(data, '\n') {
			t.Fatal("expected a single SSE data line")
		}
		var event struct {
			Timestamp float64
			Window    string
			HTML      string
		}
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Timestamp != 101 || !strings.Contains(event.HTML, ">Dynamic</td>") || !strings.Contains(event.HTML, ">No lease</td>") {
			t.Fatal("bad event after lease replacement")
		}
		if !strings.Contains(event.HTML, "Reassigned") || !strings.Contains(event.HTML, ">Static</td>") {
			t.Fatal("previous lease missing from streamed table")
		}
		if event.Window != window.ID || !strings.Contains(get("/?window="+window.ID, 200), event.HTML) {
			t.Fatalf("stream and page disagree on range %s", window.ID)
		}
	}
	if get("/?window=unknown", 200) != get("/", 200) {
		t.Fatal("unknown window did not use default")
	}
	s = status.Snapshot{}
	if err := json.Unmarshal([]byte(get("/status.json", 200)), &s); err != nil || s.Timestamp != 101 ||
		len(s.DHCP.Leases) != 1 || s.DHCP.Leases[0].Hostname != "" || len(s.DHCP.Past) != 1 ||
		s.DHCP.Past[0].Hostname != "" || s.DHCP.Past[0].Reason != "Reassigned" {
		t.Fatal("dashboard must not mutate collector data")
	}
}

type eventRecorder struct {
	*httptest.ResponseRecorder
	afterWrite func()
}

func (w *eventRecorder) Write(p []byte) (int, error) {
	defer w.afterWrite()
	return w.ResponseRecorder.Write(p)
}
