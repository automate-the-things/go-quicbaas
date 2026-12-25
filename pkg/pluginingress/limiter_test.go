package pluginingress

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func addr(s string) netip.Addr           { return netip.MustParseAddr(s) }
func newClock() *clock                   { return &clock{t: time.Unix(1_700_000_000, 0)} }
func takeN(l *limiter, a string, n int) (ok int) {
	for range n {
		if l.allow(addr(a)) {
			ok++
		}
	}
	return ok
}

func TestLimiterBurstThenRefill(t *testing.T) {
	c := newClock()
	l := newLimiter(2, 3, 16, c.now)
	if got := takeN(l, "192.0.2.1", 5); got != 3 {
		t.Fatalf("allowed %d of 5 at once, want the burst of 3", got)
	}
	c.advance(time.Second)
	if got := takeN(l, "192.0.2.1", 5); got != 2 {
		t.Fatalf("allowed %d after 1s at 2/s, want 2", got)
	}
	if !l.allow(addr("192.0.2.2")) {
		t.Fatal("another client was limited by the first one's bucket")
	}
}

func TestClientKeyIPv6Prefix(t *testing.T) {
	c := newClock()
	l := newLimiter(0.001, 1, 16, c.now)
	if !l.allow(addr("2001:db8:1:2::1")) {
		t.Fatal("first client of a /64 refused")
	}
	if l.allow(addr("2001:db8:1:2::ffff")) {
		t.Fatal("a second address of the same /64 had a bucket of its own")
	}
	if !l.allow(addr("2001:db8:1:3::1")) {
		t.Fatal("a client of another /64 was refused")
	}
	if clientKey(addr("::ffff:192.0.2.7")) != clientKey(addr("192.0.2.7")) {
		t.Fatal("an IPv4-mapped address is keyed apart from its IPv4 address")
	}
	if k := clientKey(addr("fe80::1%eth0")); k != netip.MustParsePrefix("fe80::/64") {
		t.Fatalf("zoned address key = %s, want fe80::/64", k)
	}
}

// Once the table is full, idle buckets are swept; when none is idle, new
// clients share the overflow bucket and stay limited.
func TestLimiterBoundedTable(t *testing.T) {
	c := newClock()
	l := newLimiter(1, 1, 2, c.now)
	_ = l.allow(addr("192.0.2.1"))
	_ = l.allow(addr("192.0.2.2"))
	if !l.allow(addr("192.0.2.3")) {
		t.Fatal("first client past the bound refused; the overflow bucket starts full")
	}
	if l.allow(addr("192.0.2.4")) {
		t.Fatal("second client past the bound allowed; the overflow bucket is shared")
	}
	if len(l.buckets) != 2 {
		t.Fatalf("table holds %d buckets, want the bound 2", len(l.buckets))
	}
	c.advance(2 * time.Second)
	if !l.allow(addr("192.0.2.5")) {
		t.Fatal("new client refused after the idle buckets refilled")
	}
	if _, ok := l.buckets[clientKey(addr("192.0.2.5"))]; !ok {
		t.Fatal("idle buckets were not swept to make room")
	}
}

func TestParseCapEff(t *testing.T) {
	v, err := parseCapEff("Name:\tx\nCapInh:\t0000000000000000\nCapEff:\t0000000000000400\n")
	if err != nil || v != 1<<capNetBindService {
		t.Fatalf("parseCapEff = %x, %v; want bit 10", v, err)
	}
	if _, err := parseCapEff("Name:\tx\n"); err == nil {
		t.Fatal("status with no CapEff line parsed")
	}
	if _, err := parseCapEff("CapEff:\tzz\n"); err == nil {
		t.Fatal("bad CapEff parsed")
	}
	if n, err := parsePortStart("1024\n"); err != nil || n != 1024 {
		t.Fatalf("parsePortStart = %d, %v", n, err)
	}
	if _, err := parsePortStart("x"); err == nil {
		t.Fatal("bad port start parsed")
	}
}

func TestCheckPrivilegedPort(t *testing.T) {
	dir := t.TempDir()
	start, status := filepath.Join(dir, "start"), filepath.Join(dir, "status")
	oldStart, oldStatus := procUnprivilegedPortMin, procSelfStatus
	procUnprivilegedPortMin, procSelfStatus = start, status
	t.Cleanup(func() { procUnprivilegedPortMin, procSelfStatus = oldStart, oldStatus })
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(start, "1024\n")
	write(status, "CapEff:\t0000000000000000\n")
	if err := checkPrivilegedPort(53); !errors.Is(err, ErrPrivilegedPort) {
		t.Fatalf("port 53 without the capability = %v, want ErrPrivilegedPort", err)
	}
	write(status, "CapEff:\t0000000000000400\n")
	if err := checkPrivilegedPort(53); err != nil {
		t.Fatalf("port 53 with CAP_NET_BIND_SERVICE = %v", err)
	}
	write(start, "0\n")
	write(status, "CapEff:\t0000000000000000\n")
	if err := checkPrivilegedPort(53); err != nil {
		t.Fatalf("port 53 above the unprivileged start = %v", err)
	}
}
