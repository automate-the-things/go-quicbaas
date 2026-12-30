package pluginingress

import (
	"net/netip"
	"sync"
	"time"
)

// sweepInterval spaces the scans for idle buckets once a limiter is full, so a
// flood of new addresses does not make every admission walk the whole table.
const sweepInterval = time.Second

// limiter is a token bucket per client key, bounded in the number of keys it
// holds. One mutex guards every field.
type limiter struct {
	mu        sync.Mutex
	rate      float64
	burst     float64
	max       int
	buckets   map[netip.Prefix]*bucket
	overflow  bucket
	lastSweep time.Time
	now       func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(rate float64, burst, maxClients int, now func() time.Time) *limiter {
	return &limiter{
		rate:     rate,
		burst:    float64(burst),
		max:      maxClients,
		buckets:  make(map[netip.Prefix]*bucket),
		overflow: bucket{tokens: float64(burst), last: now()},
		now:      now,
	}
}

// clientKey is what a client is limited by: an IPv4 address, or the
// IPv6PrefixBits prefix of an IPv6 address. An invalid address yields the
// zero prefix, which is one key like any other: it is limited, never exempt.
func clientKey(a netip.Addr) netip.Prefix {
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return netip.PrefixFrom(a, 32)
	}
	p, err := a.Prefix(IPv6PrefixBits)
	if err != nil {
		return netip.Prefix{}
	}
	return p
}

// allow takes one token from the client's bucket and reports whether there
// was one.
func (l *limiter) allow(a netip.Addr) bool {
	key := clientKey(a)
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.max {
			l.sweep(now)
		}
		if len(l.buckets) >= l.max {
			return l.overflow.take(now, l.rate, l.burst)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	return b.take(now, l.rate, l.burst)
}

// sweep drops every bucket that has refilled to its burst: such a bucket is
// the same as a new one, so dropping it changes no client's limit. The caller
// holds l.mu.
func (l *limiter) sweep(now time.Time) {
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < sweepInterval {
		return
	}
	l.lastSweep = now
	for k, b := range l.buckets {
		if b.level(now, l.rate, l.burst) >= l.burst {
			delete(l.buckets, k)
		}
	}
}

func (b *bucket) level(now time.Time, rate, burst float64) float64 {
	elapsed := now.Sub(b.last).Seconds()
	if elapsed <= 0 {
		return b.tokens
	}
	return min(burst, b.tokens+elapsed*rate)
}

func (b *bucket) take(now time.Time, rate, burst float64) bool {
	b.tokens = b.level(now, rate, burst)
	if now.After(b.last) {
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
