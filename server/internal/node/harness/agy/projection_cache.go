package agy

import (
	"maps"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// projectionIndex shares frozen buckets across generations and copies only buckets with new data.
type projectionIndex[K comparable, V any] struct {
	buckets [64]map[K]V
	owned   uint64
}

func (i projectionIndex[K, V]) fork() projectionIndex[K, V] {
	i.owned = 0
	return i
}

func (i *projectionIndex[K, V]) get(key K, hash uint64) (V, bool) {
	v, found := i.buckets[hash%64][key]
	return v, found
}

func (i *projectionIndex[K, V]) set(key K, hash uint64, value V) {
	index := hash % 64
	bit := uint64(1) << index
	if i.buckets[index] == nil {
		i.buckets[index] = make(map[K]V)
	} else if i.owned&bit == 0 {
		i.buckets[index] = maps.Clone(i.buckets[index])
	}
	i.owned |= bit
	i.buckets[index][key] = value
}

type projectionTurns struct {
	reducer *turnmodel.Reducer
	prefix  int
}

func (c *projectionTurns) advance(items []proto.Item, stable int) turnmodel.Snapshot {
	r := c.reducer.Fork()
	for _, item := range items[c.prefix:stable] {
		r.Observe(item)
	}
	c.reducer, c.prefix = r, stable
	if stable != len(items) {
		r = r.Fork()
		for _, item := range items[stable:] {
			r.Observe(item)
		}
	}
	return r.Snapshot()
}
