package collector

import (
	"slices"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

// Each collector has one immutable, priority-ordered set of paths. A restart
// (including a configuration change) starts a new series on that node.
type history struct {
	last    float64
	paths   []status.Path
	samples []status.Sample
}

type total struct {
	bits    float64
	missing string
}

func (t *total) add(current, previous *uint64, seconds float64) string {
	switch {
	case current == nil:
		t.missing = "Unavailable"
	case previous == nil || seconds <= 0 || seconds > 3:
		t.missing = "Sampling…"
	case *current < *previous:
		t.missing = "Counter reset"
	default:
		bits := float64(*current-*previous) * 8 / seconds
		t.bits += bits
		return status.FormatRate(bits)
	}
	return t.missing
}

func (t *total) result() (string, *float64) {
	if t.missing != "" {
		return t.missing, nil
	}
	return status.FormatRate(t.bits), &t.bits
}

func (h *history) update(s *status.Snapshot) {
	seconds := s.Timestamp - h.last
	if h.paths == nil || seconds <= 0 {
		h.paths = make([]status.Path, len(s.Paths))
		h.samples = nil
	}
	var down, up total
	for i := range s.Paths {
		p, old := &s.Paths[i], &h.paths[i]
		p.Download = down.add(p.RXBytes, old.RXBytes, seconds)
		p.Upload = up.add(p.TXBytes, old.TXBytes, seconds)
	}
	point := status.Sample{Start: h.last, End: s.Timestamp}
	s.Download, point.Download = down.result()
	s.Upload, point.Upload = up.result()
	for len(h.samples) > 0 && h.samples[0].End <= s.Timestamp-status.HistorySeconds {
		h.samples = h.samples[1:]
	}
	if h.last > 0 && seconds > 0 && seconds <= 3 {
		h.samples = append(h.samples, point)
	}
	h.paths = append(h.paths[:0], s.Paths...)
	h.last = s.Timestamp
	s.History = slices.Clone(h.samples)
}
