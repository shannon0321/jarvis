package browserlogin

import (
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Charge every admitted check before hashing. The global bucket also bounds
// the number of source entries retained during the failure history window.
const (
	burst     = 12
	refill    = 30 * time.Second
	history   = 30 * time.Minute
	maxChecks = 2
)

type outcome int

const (
	unchecked outcome = iota
	mismatch
	matched
)

type attempts struct {
	failures       int
	busy           bool
	until, expires time.Time
}

type limits struct {
	mu      sync.Mutex
	sources map[netip.Prefix]attempts
	active  int
	// Each reservation pushes next forward by one refill interval.
	next time.Time
}

// Only a local reverse proxy may supply the client address. Use the hop
// appended by the proxy, never an arbitrary client-supplied prefix of the list.
// These hints partition throttling only. No source bypasses the global limit.
func source(r *http.Request) netip.Prefix {
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr().Unmap()
	if ip.IsLoopback() {
		value := r.Header.Get("CF-Connecting-IP")
		if chain := r.Header.Values("X-Forwarded-For"); len(chain) > 0 {
			last := chain[len(chain)-1]
			value = last[strings.LastIndexByte(last, ',')+1:]
		}
		if addr, err := netip.ParseAddr(strings.TrimSpace(value)); err == nil && addr.Zone() == "" {
			ip = addr.Unmap()
		}
	}
	return netip.PrefixFrom(ip, min(64, ip.BitLen())).Masked()
}

func (l *limits) begin(key netip.Prefix, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.sources[key]
	wait := max(a.until.Sub(now), l.next.Add(-(burst-1)*refill).Sub(now))
	if a.busy || l.active >= maxChecks {
		wait = max(wait, time.Second)
	}
	if wait > 0 {
		return wait
	}
	for k, entry := range l.sources {
		if !entry.busy && !now.Before(entry.expires) {
			delete(l.sources, k)
		}
	}
	if l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(refill)
	l.active++
	a = l.sources[key]
	a.busy = true
	l.sources[key] = a
	return 0
}

func (l *limits) finish(key netip.Prefix, now time.Time, result outcome) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active--
	if result == matched {
		delete(l.sources, key)
		return 0
	}
	a := l.sources[key]
	a.busy = false
	if result == unchecked {
		l.sources[key] = a
		return 0
	}
	a.expires = now.Add(history)
	a.failures++
	if a.failures >= 3 {
		backoff := 5 * time.Second << min(a.failures-3, 8)
		a.until = now.Add(min(backoff, 15*time.Minute))
	}
	l.sources[key] = a
	return max(0, a.until.Sub(now), l.next.Add(-(burst-1)*refill).Sub(now))
}
