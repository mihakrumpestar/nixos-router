package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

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
	s.DHCP.Leases[0].MAC = "AA:BB:CC:DD:EE:00"
	if err := status.Publish(d.path, &s); err != nil {
		t.Fatal(err)
	}
	for _, window := range windows {
		// Read one event through the HTTP handler. Cancel after the first
		// write rather than sleeping until the next polling interval.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		w := &eventRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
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
		if event.Window != window.ID || !strings.Contains(get("/?window="+window.ID, 200), event.HTML) {
			t.Fatalf("stream and page disagree on range %s", window.ID)
		}
	}
	if get("/?window=unknown", 200) != get("/", 200) {
		t.Fatal("unknown window did not use default")
	}
	if err := json.Unmarshal([]byte(get("/status.json", 200)), &s); err != nil || s.Timestamp != 101 || s.DHCP.Leases[0].Hostname != "" {
		t.Fatal("dashboard must not mutate collector data")
	}
}

type eventRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *eventRecorder) Write(p []byte) (int, error) {
	defer w.cancel()
	return w.ResponseRecorder.Write(p)
}
