package collector

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

type leaseReader struct {
	files  [3]logCursor
	active map[string]status.Lease
	past   []leaseEnd
	now    int64
}

type leaseEnd struct {
	status.PastLease
	order int64 // observation time if the actual end isn't recorded
}

func (r *leaseReader) read(base string, now int64) ([]status.Lease, []status.PastLease, error) {
	// A partial or missing generation cannot contribute history. Keep the
	// last successful observations for the next complete replay.
	previous := leaseReader{now: r.now, past: slices.Clone(r.past)}
	if err := r.update(base, now); err != nil {
		*r = previous
		return nil, nil, err
	}
	leases := make([]status.Lease, 0, len(r.active))
	for _, l := range r.active {
		leases = append(leases, l)
	}
	slices.SortFunc(leases, func(a, b status.Lease) int { return strings.Compare(a.IP, b.IP) })
	past := make([]status.PastLease, len(r.past))
	for i, entry := range r.past {
		past[i] = entry.PastLease
	}
	return leases, past, nil
}

func (r *leaseReader) update(base string, now int64) error {
	// Only the last file is append-only. A change to either LFC generation
	// invalidates all later updates, as does rolling back the expiry clock.
	var files [3]logFile
	replay := r.active == nil || now < r.now
	const limit = 16 << 20
	var total int64
	for i, path := range []string{base + ".2", base + ".1", base} {
		f, err := openLog(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			defer f.Close()
			if f.info.Size() > limit-total {
				return errors.New("Kea lease files exceed 16 MiB")
			}
			total += f.info.Size()
			files[i] = f
		}
		c := r.files[i]
		if !c.unchanged(f) && (i != len(files)-1 || !c.canAppend(f)) {
			replay = true
		}
	}
	if total == 0 {
		return errors.New("no Kea lease data")
	}
	var before map[string]status.Lease
	if replay {
		// LFC drops old rows. Keep completed observations, not stale assignments.
		if now < r.now {
			r.past = nil
		} else {
			before = r.active
		}
		r.files = [3]logCursor{}
		r.active = make(map[string]status.Lease)
	}
	r.now = now
	apply := func(offset int64, line []byte) error {
		return r.apply(offset, line, before)
	}
	for i, f := range files {
		if f.File == nil {
			continue
		}
		if err := r.files[i].scan(f, 0, apply); err != nil {
			return err
		}
		if f.info.Size() > 0 && r.files[i].offset == 0 {
			return errors.New("incomplete Kea lease header")
		}
	}
	// Fold all renewals before aging leases, including during cold replay.
	r.expire()
	// LFC may leave only the new owner. A missing row alone, however,
	// is not evidence that the previous client released its address.
	for ip, old := range before {
		if l, ok := r.active[ip]; ok && old.Expires > now && old.MAC != l.MAC {
			r.end(old, "Reassigned", 0)
		}
	}
	return nil
}

func (r *leaseReader) expire() {
	for ip, l := range r.active {
		if l.Expires <= r.now {
			r.end(l, "Expired", l.Expires)
			delete(r.active, ip)
		}
	}
}

func (r *leaseReader) end(l status.Lease, reason string, ended int64) {
	const limit = 256
	order := ended
	if order == 0 {
		order = r.now
	}
	pos := len(r.past)
	for i, p := range r.past {
		if p.IP == l.IP && p.MAC == l.MAC && p.Expires == l.Expires {
			return // already observed before an LFC replay
		}
		if pos == len(r.past) && order >= p.order {
			pos = i
		}
	}
	if pos < limit {
		p := status.PastLease{Lease: l, Reason: reason, Ended: ended}
		if len(r.past) == limit {
			r.past = r.past[:limit-1]
		}
		r.past = slices.Insert(r.past, pos, leaseEnd{p, order})
	}
}

var (
	leaseMAC  = regexp.MustCompile(`^[[:xdigit:]]{2}(:[[:xdigit:]]{2}){5}$`)
	leaseHost = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,253}$`)
)

func (r *leaseReader) apply(offset int64, line []byte, before map[string]status.Lease) error {
	if offset != 0 && len(line) < len("0.0.0.0,,,,,,,,,") {
		return nil
	}
	// Kea escapes embedded commas as &#x2c. Do not retain client IDs or
	// user context, even indirectly via substrings of the original line.
	f := bytes.SplitN(line, []byte{','}, 11)
	if offset == 0 {
		if len(f) < 10 || string(f[0]) != "address" || string(f[1]) != "hwaddr" ||
			string(f[3]) != "valid_lifetime" || string(f[4]) != "expire" ||
			string(f[8]) != "hostname" || string(f[9]) != "state" {
			return errors.New("invalid Kea lease header")
		}
		return nil
	}
	if len(f) < 10 || len(f[0]) > 15 {
		return nil
	}
	ip := string(f[0])
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return nil
	}
	// A later row supersedes the old one even when it is no longer active.
	old, assigned := r.active[ip]
	delete(r.active, ip)
	lifetime, err := strconv.ParseUint(string(f[3]), 10, 32)
	if err != nil || len(f[4]) > 10 {
		return nil
	}
	expire, err := strconv.ParseUint(string(f[4]), 10, 64)
	if err != nil {
		return nil
	}
	expires := int64(expire)
	state := string(f[9])
	// Kea writes a zero-lifetime copy on deletion. Its expire field is
	// the last client transaction, NOT the time of DHCPRELEASE.
	if lifetime == 0 || state == "3" {
		if assigned && (state == "0" || state == "3") {
			r.end(old, "Released", 0)
		}
		return nil
	}
	if (state != "0" && state != "2") || expires == 0 || !leaseMAC.Match(f[1]) {
		return nil
	}
	l := status.Lease{IP: ip, MAC: strings.ToLower(string(f[1])), Expires: expires}
	if before[ip].MAC == l.MAC {
		delete(before, ip) // replay has this client's own renewal/termination records
	}
	if leaseHost.Match(f[8]) {
		l.Hostname = string(f[8])
	}
	if state == "2" { // expired and reclaimed; Kea clears the hostname
		if assigned && old.MAC == l.MAC && old.Expires == expires {
			l = old
		}
		if expires <= r.now {
			r.end(l, "Expired", expires)
		}
		return nil
	}
	start := expires - int64(lifetime)
	if assigned {
		if old.Expires <= r.now && old.Expires < start {
			r.end(old, "Expired", old.Expires)
		} else if old.MAC != l.MAC {
			r.end(old, "Reassigned", 0)
		}
	}
	// A renewal may finish writing after we observed expiry. Kea's
	// expire - valid_lifetime gives the actual client transaction time.
	for i, p := range r.past {
		if p.IP == ip && p.MAC == l.MAC && p.Reason == "Expired" && start <= p.Ended && p.Ended < expires {
			r.past = slices.Delete(r.past, i, i+1)
			break
		}
	}
	if len(r.active) >= 1024 {
		if expires <= r.now {
			r.end(l, "Expired", expires)
			return nil
		}
		r.expire()
		if len(r.active) >= 1024 {
			return errors.New("too many active Kea leases")
		}
	}
	r.active[ip] = l
	return nil
}
