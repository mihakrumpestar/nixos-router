package web

import (
	"strings"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func TestViewGraph(t *testing.T) {
	zero, peak, older := 0.0, 2.0, 100.0
	s := status.Snapshot{Node: "edge-1", Timestamp: 100, History: []status.Sample{
		{Start: 39, End: 40, Download: &older},
		{Start: 39, End: 41, Download: &peak},
		{Start: 41, End: 42, Download: &zero},
		{Start: 42, End: 43},
		{Start: 43, End: 44, Download: &peak},
	}}
	down := windows[0].graphs(&s)[0]
	if strings.Count(down.Line, "M") != 2 || strings.Count(down.Area, "Z") != 2 || down.Average != "1.33 bit/s" || down.Peak != "2 bit/s" || len(down.Points) != 3 || down.Points[0].X != 10 || down.Points[1].Y != 160 {
		t.Fatalf("gap, clipping or observed average lost: %+v", down)
	}
	checkView(t, s, `id="download-line" d="`+down.Line+`"`, "No samples yet")
	s.History = []status.Sample{{Start: 99, End: 100, Upload: &zero}}
	up := windows[0].graphs(&s)[1]
	if !up.HasData || up.Peak != "0 bit/s" || up.Points[0].Y != 160 || up.Points[0].X != 600 {
		t.Errorf("zero upload should be visible at baseline, got %+v", up)
	}
}

func TestChartRanges(t *testing.T) {
	s := status.Snapshot{Timestamp: 900}
	for i := range 900 {
		rate := 1e6
		if i == 604 {
			rate = 5e6
		}
		if i == 10 {
			rate = 8e6
		}
		s.History = append(s.History, status.Sample{Start: float64(i), End: float64(i + 1), Download: &rate})
	}
	for _, tt := range []struct{ id, peak, avg string }{
		{"1m", "1 Mbit/s", "1 Mbit/s"},
		{"5m", "5 Mbit/s", "1.01 Mbit/s"},
		{"15m", "8 Mbit/s", "1.01 Mbit/s"},
	} {
		g := windowFor(tt.id).graphs(&s)
		if g[0].Peak != tt.peak || g[0].Average != tt.avg || len(g[0].Points) != 60 || g[1].HasData || g[1].Area != "" {
			t.Errorf("%s: peak %s avg %s points %d", tt.id, g[0].Peak, g[0].Average, len(g[0].Points))
		}
	}
	s.History[897].Download = nil
	long := windowFor("15m").graphs(&s)[0]
	if strings.Count(long.Line, "M") != 2 || strings.Count(long.Area, "Z") != 2 || long.Points[0].Time.Unix() != 11 || long.Points[0].Value != "8 Mbit/s" {
		t.Fatal("long range hid a gap or moved the peak timestamp")
	}
}

func TestChartUnevenSampling(t *testing.T) {
	low, high := 1e6, 4e6
	s := status.Snapshot{Timestamp: 100, History: []status.Sample{
		{Start: 39, End: 41, Download: &high},
		{Start: 41, End: 43, Download: &low},
		{Start: 43, End: 44}, // No counter reading, not idle.
		{Start: 97, End: 98, Download: &high},
	}}
	g := windowFor("1m").graphs(&s)[0]
	// Only the last second of the first observation is in the window.
	// (4*1 + 1*2 + 4*1) / 4 = 2.5 Mbit/s, not a mean of the three rates.
	if g.Average != "2.5 Mbit/s" || g.Peak != "4 Mbit/s" || strings.Count(g.Line, "M") != 2 {
		t.Errorf("incorrect partial-window statistics: %+v", g)
	}
}
