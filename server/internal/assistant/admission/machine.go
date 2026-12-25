// Package admission checks resources for new execution sessions.
package admission

import (
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func admissionMessage(key string, args ...i18n.Args) *i18n.Message {
	return i18n.Err(key, args...).(*i18n.Message)
}

// Facts is the resource view the gate uses for one machine.
type Facts struct {
	Cores                  int
	Load                   *float64 // nil: the node did not report a load average (e.g. Windows), so the load condition is skipped
	Available, Total, Swap int64
	// claudeProcs nil: the node did not report a count, so the process condition is skipped; replaced by the fleet's
	// working-session count when a snapshot exists
	claudeProcs *int
}

// New validates a machine snapshot at the time of the admission decision.
func New(now time.Time, m *proto.Machine, sample *proto.MetricSample) (Facts, bool, *i18n.Message) {
	if m == nil {
		return Facts{}, false, nil // not retained by the resource layer: nothing to decide on
	}
	if sample == nil {
		return Facts{}, true, admissionMessage("assistant-tasks.admission_no_metrics")
	}
	if now.Sub(time.Unix(sample.T, 0)) > 30*time.Second {
		return Facts{}, true, admissionMessage("assistant-tasks.admission_stale")
	}
	if m.System == nil || m.System.Cores <= 0 {
		return Facts{}, true, admissionMessage("assistant-tasks.admission_no_cores")
	}
	if sample.MemTotal <= 0 || sample.MemUsed < 0 || sample.MemUsed > sample.MemTotal {
		return Facts{}, true, admissionMessage("assistant-tasks.admission_memory_ambiguous")
	}
	return Facts{
		Cores: m.System.Cores, Total: sample.MemTotal, Swap: sample.SwapUsed,
		Load:        sample.Load, // nil on nodes without a load average, such as Windows: the load check skips it
		Available:   sample.MemTotal - sample.MemUsed,
		claudeProcs: sample.ClaudeProcs,
	}, true, nil
}

func (facts Facts) Small() bool { return facts.Total > 0 && facts.Total <= 8<<30 }

// Check applies the smaller of configured and physical limits. Reserve
// half a GiB for each launch not yet visible in the next metrics sample.
// Old swap alone must not block an otherwise recovered machine, and the
// swap headroom scales down with an explicitly lowered minMemory floor.
func (facts Facts) Check(minMemory int64, maxProcs int, loadPerCore float64, claims, working int, has bool) *i18n.Message {
	if has {
		facts.claudeProcs = &working
	}
	if facts.Small() {
		maxProcs = min(maxProcs, 3)
		count := claims
		if facts.claudeProcs != nil {
			count += *facts.claudeProcs
		}
		if count >= maxProcs {
			return admissionMessage("assistant-tasks.admission_parallel", i18n.Args{"count": count, "limit": maxProcs})
		}
		minMemory += int64(claims) << 29
		swapAvailable := facts.Total * 3 / 8
		if minMemory < swapAvailable && minMemory+minMemory/2 < swapAvailable {
			swapAvailable = minMemory + minMemory/2
		}
		if facts.Swap >= facts.Total/4 && facts.Available < swapAvailable {
			return admissionMessage("assistant-tasks.admission_swap", i18n.Args{"swap": Bytes(facts.Swap), "available": Bytes(facts.Available)})
		}
	}
	if facts.Available < minMemory {
		return admissionMessage("assistant-tasks.admission_memory", i18n.Args{
			"available": Bytes(facts.Available), "limit": Bytes(minMemory)})
	}
	if facts.claudeProcs != nil && *facts.claudeProcs+claims >= maxProcs {
		return admissionMessage("assistant-tasks.admission_procs", i18n.Args{
			"count": *facts.claudeProcs + claims, "limit": maxProcs})
	}
	if facts.Load != nil && *facts.Load > float64(facts.Cores)*loadPerCore {
		return admissionMessage("assistant-tasks.admission_load", i18n.Args{
			"load": fmt.Sprintf("%.1f", *facts.Load), "cores": facts.Cores, "multiplier": loadPerCore})
	}
	return nil
}

// Bytes renders a byte size with binary units for the denial sentences; units are language-neutral.
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, symbol := float64(n), ""
	for _, s := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		symbol = s
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, symbol)
}
