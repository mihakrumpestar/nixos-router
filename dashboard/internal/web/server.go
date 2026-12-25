// Package web serves the dashboard from published snapshots on loopback.
package web

import (
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"time"
)

//go:embed static/live.js static/style.css
var assets embed.FS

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
	controller := http.NewResponseController(w)
	if controller.Flush() != nil || r.Method == http.MethodHead {
		return
	}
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
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil || controller.Flush() != nil {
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
	d := server{path: snapshotPath}
	httpServer := http.Server{
		Addr:              addr,
		Handler:           d.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	return httpServer.ListenAndServe()
}
