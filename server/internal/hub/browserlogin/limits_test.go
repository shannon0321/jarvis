package browserlogin

import (
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourcesUseOnlyLocalProxyHints(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ peer, chain, client, want string }{
		{"192.0.2.10:1", "192.0.2.42", "192.0.2.43", "192.0.2.10/32"},
		{"[::ffff:192.0.2.10]:2", "", "", "192.0.2.10/32"},
		{"[2001:db8::12]:2", "", "", "2001:db8::/64"},
		{"127.0.0.1:1", "192.0.2.42, 192.0.2.43", "192.0.2.44", "192.0.2.43/32"},
		{"[::1]:1", "", "2001:db8::99", "2001:db8::/64"},
		{"127.0.0.1:1", "invalid", "192.0.2.43", "127.0.0.1/32"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = tc.peer
		if tc.chain != "" {
			r.Header.Set("X-Forwarded-For", tc.chain)
		}
		r.Header.Set("CF-Connecting-IP", tc.client)
		if got := source(r).String(); got != tc.want {
			t.Errorf("peer %s: got %s, want %s", tc.peer, got, tc.want)
		}
	}
}

func TestDistributedAttemptsShareOneBudget(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	now := time.Unix(0, 0)
	key := netip.MustParsePrefix("192.0.2.1/32")
	for i := range burst {
		k := netip.PrefixFrom(key.Addr().Next(), 32)
		key = k
		if wait := d.limits.begin(k, now); wait != 0 {
			t.Fatalf("attempt %d: %v", i, wait)
		}
		d.limits.finish(k, now, mismatch)
	}
	if wait := d.limits.begin(key, now); wait != refill {
		t.Fatalf("retry %v", wait)
	}
	if wait := d.limits.begin(key, now.Add(refill)); wait != 0 {
		t.Fatalf("refill %v", wait)
	}
	d.limits.finish(key, now.Add(refill), matched)
	if wait := d.limits.begin(key, now.Add(refill)); wait != refill {
		t.Fatalf("success refunded global budget: %v", wait)
	}
}

func TestConcurrentAdmissionReservesBeforeVerification(t *testing.T) {
	t.Parallel()
	for _, sameSource := range []bool{true, false} {
		d := New(Dependencies{})
		var admitted atomic.Int32
		var group sync.WaitGroup
		for i := range 32 {
			group.Go(func() {
				ip := netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})
				if sameSource {
					ip = netip.MustParseAddr("192.0.2.1")
				}
				if d.limits.begin(netip.PrefixFrom(ip, 32), time.Unix(0, 0)) == 0 {
					admitted.Add(1)
				}
			})
		}
		group.Wait()
		want := int32(maxChecks)
		if sameSource {
			want = 1
		}
		if admitted.Load() != want {
			t.Fatalf("admitted %d, want %d", admitted.Load(), want)
		}
	}
}

func TestFailureCooldownCapsAndExpires(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	now := time.Unix(0, 0)
	key := netip.MustParsePrefix("192.0.2.1/32")
	for _, seconds := range []int{0, 0, 5, 10, 20, 40, 80, 160, 320, 640, 900, 900} {
		if wait := d.limits.begin(key, now); wait != 0 {
			t.Fatalf("admission %v", wait)
		}
		wait := d.limits.finish(key, now, mismatch)
		if wait != time.Duration(seconds)*time.Second {
			t.Fatalf("cooldown %v, want %ds", wait, seconds)
		}
		now = now.Add(wait)
	}
	now = now.Add(history)
	if d.limits.begin(key, now) != 0 || d.limits.finish(key, now, mismatch) != 0 {
		t.Fatal("failure history did not expire")
	}
}
