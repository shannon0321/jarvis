package codex

import (
	"sync"
)

// OriginCache caches a rollout's immutable header once it is available.
type OriginCache struct{ entries sync.Map }

func (cache *OriginCache) Read(path string) Origin {
	if v, ok := cache.entries.Load(path); ok {
		return v.(Origin)
	}
	o, ok := ReadOrigin(path)
	if ok {
		cache.entries.Store(path, o)
	}
	return o
}
