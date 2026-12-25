package pprofdiag

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProfilesAreOffUnlessAskedForAndOnlyOnALoopbackAddress(t *testing.T) {
	if bound, err := Start(t.Context(), "  ", nil); bound != "" || err != nil {
		t.Fatalf("an empty address served profiles on %q (%v)", bound, err)
	}
	for _, addr := range []string{":6061", "0.0.0.0:6061", "[::]:6061", "203.0.113.20:6061", "localhost:6061", "example.com:6061",
		"127.0.0.1", "127.0.0.1:http", "127.0.0.1:70000"} {
		ctx, cancel := context.WithCancel(t.Context())
		if bound, err := Start(ctx, addr, nil); err == nil || bound != "" {
			t.Errorf("%q: served on %q", addr, bound)
		}
		cancel()
	}
	for _, addr := range []string{"127.0.0.1:6061", "127.0.0.2:0", "[::1]:0"} {
		if err := loopback(addr); err != nil {
			t.Errorf("%q refused: %v", addr, err)
		}
	}
}

func serve(t *testing.T, host, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Host = host
	w := httptest.NewRecorder()
	Handler("127.0.0.1:6061").ServeHTTP(w, r)
	return w
}

func TestTheProfilesAnswerOnlyRequestsAddressedToTheirAddress(t *testing.T) {
	if w := serve(t, "rebound.example:6061", "/debug/pprof/heap"); w.Code != http.StatusMisdirectedRequest {
		t.Fatalf("a request for another host = %d", w.Code)
	}
	w := serve(t, "127.0.0.1:6061", "/debug/pprof/")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/debug/pprof/heap") || !strings.Contains(w.Body.String(), "/debug/pprof/profile") {
		t.Fatalf("index = %d %q", w.Code, w.Body)
	}
	heap := serve(t, "127.0.0.1:6061", "/debug/pprof/heap?gc=1")
	if heap.Code != http.StatusOK || !bytes.HasPrefix(heap.Body.Bytes(), []byte{0x1f, 0x8b}) {
		t.Fatalf("heap = %d, %d bytes, not a gzipped profile", heap.Code, heap.Body.Len())
	}
	goroutines := serve(t, "127.0.0.1:6061", "/debug/pprof/goroutine?debug=1")
	if goroutines.Code != http.StatusOK || !strings.Contains(goroutines.Body.String(), "goroutine profile:") {
		t.Fatalf("goroutines = %d %q", goroutines.Code, goroutines.Body.String()[:min(80, goroutines.Body.Len())])
	}
	for _, target := range []string{"/debug/pprof/unknown", "/debug/pprof/cmdline", "/"} {
		if w := serve(t, "127.0.0.1:6061", target); w.Code != http.StatusNotFound {
			t.Errorf("%s = %d", target, w.Code)
		}
	}
}

// A CPU profile ends when its request does: a client that gives up does not leave the profiler running.
func TestACPUProfileEndsWithItsRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/debug/pprof/profile?seconds=600", nil)
	r.Host = "127.0.0.1:6061"
	w := httptest.NewRecorder()
	Handler("127.0.0.1:6061").ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("CPU profile = %d, %d bytes", w.Code, w.Body.Len())
	}
	again := httptest.NewRequestWithContext(ctx, http.MethodGet, "/debug/pprof/profile", nil)
	again.Host = "127.0.0.1:6061"
	w = httptest.NewRecorder()
	Handler("127.0.0.1:6061").ServeHTTP(w, again)
	if w.Code != http.StatusOK {
		t.Fatalf("the profiler was left running: %d %s", w.Code, w.Body)
	}
}
