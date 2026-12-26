// Package web serves the dashboard from published snapshots on loopback.
package web

import (
	"compress/gzip"
	"embed"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed static/live.js static/style.css
var assets embed.FS

// One empty file signals demand to all workers. They own the idle grace
// period, so even a short gap between groups of viewers gets a new inode.
type viewerDemand struct {
	path  string
	mu    sync.Mutex
	count int
}

func newServer(snapshotPath string) *server {
	d := &server{path: snapshotPath}
	if dir := os.Getenv("RUNTIME_DIRECTORY"); filepath.IsAbs(dir) {
		d.viewers.path = filepath.Join(dir, "active")
		d.viewers.clear() // A previous process may have exited mid-stream.
	}
	return d
}

func (v *viewerDemand) clear() {
	if err := os.Remove(v.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("clear viewer demand: %v", err)
	}
}

func (v *viewerDemand) change(delta int) {
	if v.path == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.count += delta
	if v.count == 0 {
		v.clear()
	} else if v.count == 1 && delta > 0 {
		f, err := os.OpenFile(v.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			log.Printf("signal viewer demand: %v", err)
			return
		}
		f.Close()
	}
}

func (d *server) page(w http.ResponseWriter, r *http.Request) {
	var view *dashboardView
	if f, err := d.latest(); err == nil {
		view = f.view
	} else if errors.Is(err, os.ErrNotExist) {
		view = &dashboardView{}
	} else {
		http.Error(w, "Status unavailable", http.StatusServiceUnavailable)
		return
	}
	html, err := view.render("page", windowFor(r.URL.Query().Get("window")))
	if err != nil {
		http.Error(w, "Dashboard unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(html)
}

func (d *server) events(w http.ResponseWriter, r *http.Request) {
	window := windowFor(r.URL.Query().Get("window"))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Add("Vary", "Accept-Encoding")
	// Most of the map and directories repeat across snapshots. Keep the
	// compression stream open, flushing each event before the HTTP flush.
	var out io.Writer = w
	var packed *gzip.Writer
	if acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		if r.Method != http.MethodHead {
			packed, _ = gzip.NewWriterLevel(w, gzip.BestSpeed)
			defer packed.Close()
			out = packed
		}
	}
	controller := http.NewResponseController(w)
	if controller.Flush() != nil || r.Method == http.MethodHead {
		return
	}
	d.viewers.change(1)
	defer d.viewers.change(-1)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var last *frame
	for {
		if f, err := d.latest(); err == nil && f != last {
			data, err := f.events[window.ID]()
			if err != nil {
				return
			}
			controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprintf(out, "data: %s\n\n", data); err != nil {
				return
			}
			if packed != nil && packed.Flush() != nil {
				return
			}
			if controller.Flush() != nil {
				return
			}
			last = f
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// Only opt in for an explicit, unweighted gzip token. In particular,
// gzip;q=0 must keep the original plaintext event stream.
func acceptsGzip(r *http.Request) bool {
	for _, line := range r.Header.Values("Accept-Encoding") {
		for token := range strings.SplitSeq(line, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "gzip") {
				return true
			}
		}
	}
	return false
}

func (d *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", d.page)
	mux.HandleFunc("GET /events", d.events)
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, d.path)
	})
	for _, file := range []string{"live.js", "style.css"} {
		mux.HandleFunc("GET /"+file, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, assets, "static/"+file)
		})
	}
	return mux
}

// Serve listens on a loopback address behind the authenticating proxy.
func Serve(addr, snapshotPath string) error {
	listen, err := netip.ParseAddrPort(addr)
	if err != nil || !listen.Addr().IsLoopback() {
		return errors.New("dashboard requires a loopback address")
	}
	d := newServer(snapshotPath)
	httpServer := http.Server{
		Addr:              addr,
		Handler:           d.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return httpServer.ListenAndServe()
}
