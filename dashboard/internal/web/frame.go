package web

import (
	"encoding/json"
	"os"
	"sync"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

// All readers share one immutable snapshot and, only while someone is
// watching, one rendered event per selected range. A slow client skips frames.
type frame struct {
	info   os.FileInfo
	view   *dashboardView
	events map[string]func() ([]byte, error)
}

type server struct {
	path    string
	viewers viewerDemand
	mu      sync.Mutex
	current *frame
}

func (d *server) latest() (*frame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, err := os.Stat(d.path)
	if err != nil {
		return nil, err
	}
	if f := d.current; f != nil && os.SameFile(info, f.info) && info.ModTime().Equal(f.info.ModTime()) {
		return f, nil
	}
	s, err := status.Read(d.path)
	if err != nil {
		return nil, err
	}
	f := &frame{
		info:   info,
		view:   newView(s),
		events: make(map[string]func() ([]byte, error), len(windows)),
	}
	for _, window := range windows {
		f.events[window.ID] = sync.OnceValues(func() ([]byte, error) {
			return f.view.event(window)
		})
	}
	d.current = f
	return f, nil
}

func (s *dashboardView) event(window chartWindow) ([]byte, error) {
	html, err := s.render("dashboard", window)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Timestamp float64 `json:"timestamp"`
		Window    string  `json:"window"`
		HTML      string  `json:"html"`
	}{s.Timestamp, window.ID, string(html)})
}
