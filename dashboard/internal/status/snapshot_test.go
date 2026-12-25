package status

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestPublish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	s := Snapshot{
		Node:       "edge",
		Timestamp:  100,
		DHCP:       DHCP{Leases: []Lease{}},
		Inspection: Inspection{Alerts: nil},
	}
	if err := Publish(path, &s); err != nil {
		t.Fatal(err)
	}
	first, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	info, err := first.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o007 != 0 {
		t.Errorf("snapshot exposed to other users: %v", info.Mode())
	}

	// A failed sample must not replace the last usable frame.
	s.Timestamp = math.NaN()
	if err := Publish(path, &s); err == nil {
		t.Fatal("published invalid timestamp")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"timestamp":100`, `"leases":[]`, `"alerts":null`, `"wanFresh":false`} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("snapshot missing %s", want)
		}
	}

	s.Timestamp = 101
	if err := Publish(path, &s); err != nil {
		t.Fatal(err)
	}
	next, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(info, next) {
		t.Error("updated snapshot in place, readers may observe partial data")
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Timestamp != 101 || got.Node != "edge" || got.DHCP.Leases == nil || got.Inspection.Alerts != nil {
		t.Fatalf("unexpected snapshot: %+v", got)
	}
}
