// Package rows retains fingerprints of owner list responses, never their contents.
package rows

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type snapshot struct {
	rev    string
	hashes map[string][32]byte
}

type History struct {
	mu     sync.Mutex
	recent []snapshot
}

type Answer[T any] struct {
	Todos  []T                      `json:"todos"`
	Counts assistantwire.TodoCounts `json:"counts"`
	Rows   assistantwire.TodoRows   `json:"rows_v1"`
}

// Select compares complete records so a detail-only edit also invalidates
// the selected row. Revisions identify content, independent of request order.
// A missing or expired base is answered with a complete lightweight list.
func Select[T any](h *History, since []string, list []T, counts assistantwire.TodoCounts, project func(*T) string) (Answer[T], error) {
	result := Answer[T]{Todos: make([]T, 0), Counts: counts}
	next := snapshot{hashes: make(map[string][32]byte, len(list))}
	stream := sha256.New()
	result.Rows.Order = make([]string, len(list))
	for i := range list {
		raw, err := json.Marshal(&list[i])
		if err != nil {
			return result, err
		}
		id := project(&list[i])
		result.Rows.Order[i] = id
		digest := sha256.Sum256(raw)
		next.hashes[id] = digest
		stream.Write(digest[:])
	}
	next.rev = hex.EncodeToString(stream.Sum(nil)[:16])
	result.Rows.Revision = next.rev
	var prior snapshot
	h.mu.Lock()
	for _, v := range h.recent {
		if slices.Contains(since, v.rev) {
			prior = v
			break
		}
	}
	if len(h.recent) == 0 || h.recent[0].rev != next.rev {
		h.recent = append([]snapshot{next}, h.recent[:min(7, len(h.recent))]...)
	}
	h.mu.Unlock()
	result.Rows.Base = prior.rev
	for i, id := range result.Rows.Order {
		if next.hashes[id] != prior.hashes[id] {
			result.Todos = append(result.Todos, list[i])
		}
	}
	return result, nil
}

func Latest[T any](values []T) []T { return values[max(0, len(values)-1):] }
