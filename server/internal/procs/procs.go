// Package procs caps GOMAXPROCS for Persona's hub edge and slot, manager, node and MCP bridges.
//
// Capping each process limits per-P memory and thread overhead. The control plane gets a higher cap on large hosts
// for concurrent work, while thin MCP bridges can use a lower cap.
//
// AtStart caps a process in-process with runtime.GOMAXPROCS, so the agents, extensions and tools it starts keep their
// own default, and only when the runtime's default is above the cap: an explicit value stops the runtime from following
// a container's CPU limit. A runtime default at or below the cap keeps its value and updates.
// A GOMAXPROCS variable the user sets always wins, and passes on unchanged.
//
// The slot and the manager are the hub's own children (edge -> slot -> manager). ChildEnv hands them the cap in their
// environment (GOMAXPROCS and EnvCap), limiting Ps before the runtime starts. Their AtStart then removes both
// variables from the environment their children inherit.
package procs

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

const (
	// Max is the control-plane cap on hosts with fewer than 32 CPUs.
	Max = 4
	// BigMax is the control-plane cap on hosts with at least 32 CPUs.
	BigMax = 8
	// EnvCap marks a GOMAXPROCS that ChildEnv set, not the user: the child's AtStart removes both and passes the cap
	// on to its own children.
	EnvCap      = "PERSONA_GOMAXPROCS_CAP"
	envMaxProcs = "GOMAXPROCS"
)

// capped is the cap this process runs under and hands its own children (ChildEnv); 0 when it runs uncapped. AtStart
// sets it at the process's entry, before it starts anything.
var capped int

// AtStart is the first thing a capped process does after taking over what its parent left (osproc.ReapInherited,
// hub claimInherited), before it starts any child. It removes the inherited cap variables and reapplies the current
// policy if an older parent supplied a different cap. An unmatched marker leaves the user's GOMAXPROCS in place.
func AtStart() {
	limit := defaultCap(runtime.NumCPU())
	if mark, ok := os.LookupEnv(EnvCap); ok {
		_ = os.Unsetenv(EnvCap)
		if n, err := strconv.Atoi(mark); err == nil && n > 0 && os.Getenv(envMaxProcs) == mark {
			_ = os.Unsetenv(envMaxProcs)
			if n == limit {
				capped = n
				return
			}
			runtime.SetDefaultGOMAXPROCS()
		}
	}
	AtStartCap(limit)
}

func defaultCap(cpus int) int {
	if cpus >= 32 {
		return BigMax
	}
	return Max
}

// AtStartCap lowers the runtime's default GOMAXPROCS to n and leaves an explicit GOMAXPROCS in place.
func AtStartCap(n int) {
	if os.Getenv(envMaxProcs) != "" {
		return
	}
	if runtime.GOMAXPROCS(0) > n {
		runtime.GOMAXPROCS(n)
		capped = n
	}
}

// ChildEnv is env for one of the hub's own children (the edge's slot, the slot's manager): with this process's cap
// added when it runs capped and env sets neither variable. Anything else the process starts gets its environment as
// it is, which no longer holds the cap.
func ChildEnv(env []string) []string {
	if capped == 0 {
		return env
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, envMaxProcs+"=") || strings.HasPrefix(kv, EnvCap+"=") {
			return env
		}
	}
	n := strconv.Itoa(capped)
	return append(env, envMaxProcs+"="+n, EnvCap+"="+n)
}
