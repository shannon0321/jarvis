// Package pprofdiag serves the node process's Go profiles (heap, allocations, goroutines, CPU) on a loopback address
// the owner names, to see what holds the node's memory at once instead of inferring it from the outside. It is off
// unless EnvAddr is set, it only ever listens on a loopback IP address, and it answers only requests addressed to that
// address (a page in a browser cannot reach it through a name it rebinds to the loopback).
//
// It uses runtime/pprof, not net/http/pprof: importing that registers the profiles on http.DefaultServeMux, which
// any server of the process with no handler of its own would then expose.
package pprofdiag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// EnvAddr names the environment variable that turns the profiles on: a loopback host:port, such as 127.0.0.1:6061
// (port 0 picks a free one, which is logged).
const EnvAddr = "PERSONA_NODE_PPROF_ADDR"

const (
	defaultCPU = 10 * time.Second
	maxCPU     = time.Minute
)

// profiles are the named profiles served, as runtime/pprof names them.
var profiles = []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"}

// Start serves the profiles on addr until ctx ends, and returns the address it listens on. An empty addr leaves them
// off (""). An addr that is not a loopback IP address and port is refused.
func Start(ctx context.Context, addr string, logf func(string, ...any)) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", nil
	}
	if err := loopback(addr); err != nil {
		return "", err
	}
	ln, err := osproc.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	bound := ln.Addr().String()
	server := &http.Server{Handler: Handler(bound), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: maxCPU + 30*time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && logf != nil {
			logf("pprof: %v", err)
		}
	}()
	if logf != nil {
		logf("pprof: serving Go profiles on http://%s/debug/pprof/", bound)
	}
	return bound, nil
}

// loopback accepts host:port with host a loopback IP address. A name is refused, "localhost" too: what it resolves
// to is the system's to say.
func loopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s: %w", EnvAddr, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("%s: invalid port %q", EnvAddr, port)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s: %q is not a loopback IP address; use 127.0.0.1", EnvAddr, host)
	}
	return nil
}

// Handler serves the profiles to requests addressed to bound, the address listened on.
func Handler(bound string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		for _, name := range append(slices.Clone(profiles), "profile") {
			fmt.Fprintf(w, "/debug/pprof/%s\n", name)
		}
	})
	mux.HandleFunc("GET /debug/pprof/profile", cpu)
	mux.HandleFunc("GET /debug/pprof/{name}", named)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != bound {
			http.Error(w, "pprof answers only requests addressed to "+bound, http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// named writes a named profile: the binary format go tool pprof reads, or text with ?debug=1 (or 2 for goroutines).
func named(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p := pprof.Lookup(name)
	if p == nil || !slices.Contains(profiles, name) {
		http.NotFound(w, r)
		return
	}
	debug, _ := strconv.Atoi(r.URL.Query().Get("debug"))
	if debug > 0 {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	if name == "heap" && r.URL.Query().Get("gc") == "1" {
		runtime.GC() // the heap as of now, not as of the last collection
	}
	_ = p.WriteTo(w, debug)
}

// cpu profiles the process for ?seconds= (defaultCPU; at most maxCPU), one profile at a time.
func cpu(w http.ResponseWriter, r *http.Request) {
	d := defaultCPU
	if s, err := strconv.Atoi(r.URL.Query().Get("seconds")); err == nil && s > 0 {
		d = min(time.Duration(s)*time.Second, maxCPU)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="profile"`)
	if err := pprof.StartCPUProfile(w); err != nil {
		w.Header().Del("Content-Disposition")
		http.Error(w, "a CPU profile is already running", http.StatusConflict)
		return
	}
	t := time.NewTimer(d)
	select {
	case <-t.C:
	case <-r.Context().Done():
	}
	t.Stop()
	pprof.StopCPUProfile()
}
