package collector

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

const keaHeader = "address,hwaddr,client_id,valid_lifetime,expire,subnet_id,fqdn_fwd,fqdn_rev,hostname,state,user_context\n"

func TestLeaseReplay(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	check := func(now int64, want ...status.Lease) {
		t.Helper()
		got, past, err := r.read(base, now)
		if err != nil || got == nil || past == nil || !slices.Equal(got, want) {
			t.Fatalf("leases = %+v, past = %+v, %v; want %+v", got, past, err, want)
		}
	}
	const mac = "01:23:45:67:89:ab"
	const old = "10.0.0.2," + mac + ",client,60,150,1,0,0,old,0,private\n"
	const renewed = "10.0.0.2," + mac + ",client,120,200,1,0,0,new,0,private\n"
	const other = "10.0.0.10," + mac + ",client,90,170,1,0,0,<unsafe>,0,private\n"
	writeLog(t, base+".2", keaHeader+old)
	writeLog(t, base+".1", keaHeader+renewed)
	writeLog(t, base, keaHeader+"broken\n"+other)
	second := status.Lease{IP: "10.0.0.2", MAC: mac, Hostname: "new", Expires: 200}
	first := status.Lease{IP: "10.0.0.10", MAC: mac, Expires: 170}
	check(100, first, second)
	check(170, second)
	appendLog(t, base, "10.0.0.2,"+mac+",client,0,200,1,0,0,new,0,private")
	check(171, second)
	appendLog(t, base, "\n")
	check(172)
	appendLog(t, base, renewed)
	check(173, second)
	check(200)
}

func TestLeaseRotation(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	const row = "10.0.0.2,01:23:45:67:89:ab,client,60,150,1,0,0,host,0,private\n"
	check := func(count int) {
		t.Helper()
		if got, _, err := r.read(base, 100); err != nil || got == nil || len(got) != count {
			t.Fatalf("leases = %+v, %v; want %d", got, err, count)
		}
	}
	writeLog(t, base, keaHeader+row)
	check(1)
	if err := os.Rename(base, base+".1"); err != nil {
		t.Fatal(err)
	}
	writeLog(t, base, keaHeader+strings.Replace(row, ",host,0,", ",host,1,", 1))
	check(0)
	writeLog(t, base, keaHeader)
	check(1)
	writeLog(t, base+".1", keaHeader)
	check(0)
	for _, invalid := range []string{
		strings.Replace(row, ":ab", ":zz", 1),
		strings.Replace(row, "60,150", "60,90", 1),
		strings.Replace(row, "60,150", "bad,150", 1),
	} {
		appendLog(t, base, row+invalid)
		check(0)
	}
}

func TestLeaseUnavailable(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	unavailable := func() {
		t.Helper()
		if got, past, err := r.read(base, 100); err == nil || got != nil || past != nil {
			t.Fatalf("expected unavailable leases; got %+v, %+v, %v", got, past, err)
		}
	}
	unavailable()
	writeLog(t, base, "")
	unavailable()
	writeLog(t, base, "invalid,header\n")
	unavailable()
	var rows strings.Builder
	rows.WriteString(keaHeader)
	for i := 0; i < 1025; i++ {
		fmt.Fprintf(&rows, "10.0.%d.%d,01:23:45:67:89:ab,,60,150,1,0,0,host,0,\n", i/256, i%256)
	}
	writeLog(t, base, rows.String())
	unavailable()
	writeLog(t, base, keaHeader)
	if got, past, err := r.read(base, 100); err != nil || got == nil || len(got) != 0 || past == nil || len(past) != 0 {
		t.Fatalf("header-only file = %+v, %+v, %v", got, past, err)
	}
	writeLog(t, base+".2", keaHeader)
	if err := os.Truncate(base+".2", 16<<20); err != nil {
		t.Fatal(err)
	}
	unavailable()
}

func TestLeaseHistory(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	const mac = "02:00:00:00:00:01"
	const old = "10.0.0.2," + mac + ",client,60,150,1,0,0,old,0,private\n"
	const renewed = "10.0.0.2," + mac + ",client,60,200,1,0,0,new,0,private\n"
	const other = "10.0.0.2,02:00:00:00:00:02,,100,280,1,0,0,other,0,\n"
	first := status.Lease{IP: "10.0.0.2", MAC: mac, Hostname: "new", Expires: 200}
	second := status.Lease{IP: "10.0.0.2", MAC: "02:00:00:00:00:02", Hostname: "other", Expires: 280}
	check := func(now int64, active []status.Lease, want ...status.PastLease) {
		t.Helper()
		got, past, err := r.read(base, now)
		if err != nil || got == nil || past == nil || !slices.Equal(got, active) || !slices.Equal(past, want) {
			t.Fatalf("at %d: got %+v / %+v, %v; want %+v / %+v", now, got, past, err, active, want)
		}
	}
	writeLog(t, base+".1", keaHeader+old)
	writeLog(t, base, keaHeader+renewed)
	check(175, []status.Lease{first}) // older row expired, but was renewed
	appendLog(t, base, other)
	reused := status.PastLease{Lease: first, Reason: "Reassigned"}
	check(180, []status.Lease{second}, reused)
	expired := status.PastLease{Lease: second, Reason: "Expired", Ended: 280}
	check(280, nil, expired, reused)
	check(281, nil, expired, reused)
	// Replaying after LFC rotation must not turn a reassignment into expiry.
	writeLog(t, base+".2", keaHeader+old+renewed)
	writeLog(t, base+".1", keaHeader+other)
	writeLog(t, base, keaHeader)
	check(282, nil, expired, reused)
	// LFC can discard all expired data. Keep observed history in memory.
	writeLog(t, base+".2", keaHeader)
	writeLog(t, base+".1", keaHeader)
	check(283, nil, expired, reused)
	writeLog(t, base, "incomplete")
	if got, past, err := r.read(base, 284); err == nil || got != nil || past != nil {
		t.Fatal("incomplete generation should be unavailable")
	}
	writeLog(t, base, keaHeader)
	check(285, nil, expired, reused)
	check(100, nil) // clock rollback must not leave future history
}

func TestLeaseEndMarkers(t *testing.T) {
	const prefix = "10.0.0.2,02:00:00:00:00:01,client,"
	const assignment = prefix + "60,150,1,0,0,host,0,private\n"
	lease := status.Lease{IP: "10.0.0.2", MAC: "02:00:00:00:00:01", Hostname: "host", Expires: 150}
	for _, tc := range []struct {
		name, rows, reason string
		now, ended         int64
	}{
		{"deleted", prefix + "0,90,1,0,0,host,0,\n", "Released", 120, 0},
		{"released", prefix + "0,90,1,0,0,host,3,\n" + prefix + "0,90,1,0,0,,2,\n", "Released", 170, 0},
		{"reclaimed", prefix + "60,150,1,0,0,,2,\n" + prefix + "0,90,1,0,0,,2,\n", "Expired", 170, 150},
		{"declined", prefix + "60,170,1,0,0,,1,\n", "", 120, 0},
		{"malformed", prefix + "bad,150,1,0,0,,0,\n", "", 120, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := filepath.Join(t.TempDir(), "dhcp4.leases")
			writeLog(t, base, keaHeader+assignment+tc.rows)
			var r leaseReader
			var want []status.PastLease
			if tc.reason != "" {
				want = []status.PastLease{{Lease: lease, Reason: tc.reason, Ended: tc.ended}}
			}
			active, past, err := r.read(base, tc.now)
			if err != nil || len(active) != 0 || !slices.Equal(past, want) {
				t.Fatalf("got %+v / %+v, %v; want %+v", active, past, err, want)
			}
		})
	}
}

func TestLeaseLateRenewal(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	const prefix = "10.0.0.2,02:00:00:00:00:01,,60,"
	writeLog(t, base, keaHeader+prefix+"150,1,0,0,old,0,\n"+prefix+"200,1,0,0,new,0,")
	if _, past, err := r.read(base, 150); err != nil || len(past) != 1 || past[0].Ended != 150 {
		t.Fatalf("uncommitted renewal: got %+v, %v", past, err)
	}
	if err := os.Rename(base, base+".1"); err != nil {
		t.Fatal(err)
	}
	appendLog(t, base+".1", "\n")
	writeLog(t, base, keaHeader)
	active, past, err := r.read(base, 151)
	if err != nil || len(active) != 1 || active[0].Expires != 200 || len(past) != 0 {
		t.Fatalf("renewal should replace the old observation: got %+v / %+v, %v", active, past, err)
	}
}

func TestLeaseHistoryLimit(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var rows strings.Builder
	rows.WriteString(keaHeader)
	// Deliberately reverse chronological: keep the latest ends, not the last rows.
	for i := 1100; i > 0; i-- {
		fmt.Fprintf(&rows, "10.0.%d.%d,02:00:00:00:00:01,,60,%d,1,0,0,host,0,\n", i/256, i%256, i+100)
	}
	writeLog(t, base, rows.String())
	var r leaseReader
	active, past, err := r.read(base, 1300)
	if err != nil || len(active) != 0 || len(past) != 256 {
		t.Fatalf("got %d active, %d past, %v", len(active), len(past), err)
	}
	for i, p := range past {
		if p.Ended != 1200-int64(i) || p.Reason != "Expired" {
			t.Fatalf("entry %d: %+v", i, p)
		}
	}
}

func TestLeaseCompactedReassignment(t *testing.T) {
	base := filepath.Join(t.TempDir(), "dhcp4.leases")
	var r leaseReader
	writeLog(t, base, keaHeader+"10.0.0.2,02:00:00:00:00:01,,60,150,1,0,0,old,0,\n")
	old, _, err := r.read(base, 100)
	if err != nil || len(old) != 1 {
		t.Fatal("missing initial assignment")
	}
	// Only the new owner survived compaction between polls.
	writeLog(t, base, keaHeader+"10.0.0.2,02:00:00:00:00:02,,60,170,1,0,0,new,0,\n")
	active, past, err := r.read(base, 110)
	want := []status.PastLease{{Lease: old[0], Reason: "Reassigned"}}
	if err != nil || len(active) != 1 || active[0].Hostname != "new" || !slices.Equal(past, want) {
		t.Fatalf("got %+v / %+v, %v; want %+v", active, past, err, want)
	}
}
