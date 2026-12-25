package sysmon

import (
	"os"
	"strconv"
	"time"
)

// CacheLimits are startup budgets. Read only the physical memory counter,
// without the hardware inventory or any external command.
type CacheLimits struct {
	Files                    int
	Window, Exports, History int64
	Idle                     time.Duration
}

func CacheBudget() CacheLimits { return cacheBudget(physicalMemory(), os.Getenv) }

func cacheBudget(total int64, env func(string) string) CacheLimits {
	small := total > 0 && total <= 8<<30
	value := func(key string, low, normal, limit int64) int64 {
		n, err := strconv.ParseInt(env("PERSONA_NODE_"+key), 10, 64)
		if err == nil && n > 0 && n <= limit {
			return n
		}
		if small {
			return low
		}
		return normal
	}
	return CacheLimits{
		Files:   int(value("TRANSCRIPT_FILES", 8, 16, 256)),
		Window:  value("TRANSCRIPT_WINDOW_MIB", 4, 8, 64) << 20,
		Exports: value("AGY_CACHE_MIB", 128, 512, 4096) << 20,
		Idle:    time.Duration(value("AGY_IDLE_MINUTES", 10, 30, 1440)) * time.Minute,
		History: value("GENERIC_CACHE_MIB", 64, 128, 1024) << 20,
	}
}
