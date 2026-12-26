package collector

import "testing"

func TestCPUSamples(t *testing.T) {
	var c collector
	const first = "cpu  10 5 5 80 10 0 0 0 3 2\ncpu0  0 0 0 0 0 0 0 0"
	const next = "cpu  20 8 7 140 25 4 5 1 10 3"
	if got := c.cpuUsage(first); got != nil {
		t.Fatal("first sample has no baseline")
	}
	// 25 busy ticks, 60 idle, 15 waiting. Guest ticks are already included.
	if got := c.cpuUsage(next); got == nil || *got != 25 {
		t.Fatalf("want 25%% busy, got %v", got)
	}
	for _, invalid := range []string{next, first, "", "cpu 1 2 3", "cpu0 1 2 3 4 5 6 7 8", "cpu 1 2 3 bad 5 6 7 8"} {
		if got := c.cpuUsage(invalid); got != nil {
			t.Errorf("unexpected CPU value %d for %q", *got, invalid)
		}
	}
	if c.cpuUsage(next) != nil {
		t.Fatal("reused a baseline across a missing sample")
	}
	if got := c.cpuUsage("cpu 20 8 7 141 25 4 5 1"); got == nil || *got != 0 {
		t.Fatal("idle is not missing")
	}
}

func TestMemoryUsage(t *testing.T) {
	const total = "MemTotal:  300 kB\nMemFree: 1 kB\n"
	if got := memoryUsage(total + "MemAvailable: 100 kB\n"); got == nil || *got != 67 {
		t.Fatal("expected 67% used based on available, not free memory")
	}
	if got := memoryUsage(total + "MemAvailable: 0 kB"); got == nil || *got != 100 {
		t.Fatal("zero available memory is not missing")
	}
	for _, invalid := range []string{
		"", total, "MemAvailable: 10 kB", "MemTotal: 0 kB\nMemAvailable: 0 kB",
		total + "MemAvailable: 301 kB", total + "MemAvailable: -1 kB", total + "MemAvailable: 1 MB",
	} {
		if memoryUsage(invalid) != nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestLoadAverage(t *testing.T) {
	if got := loadAverage("12.30 1.00 2.00 1/300 1234\n"); got != "12.30" {
		t.Fatalf("want 12.30, got %q", got)
	}
	for _, invalid := range []string{"", " ", "NaN", "Inf", "-0.01", "1e9", "2.0.0", "0.12x"} {
		if got := loadAverage(invalid); got != "" {
			t.Errorf("accepted %q", invalid)
		}
	}
}
