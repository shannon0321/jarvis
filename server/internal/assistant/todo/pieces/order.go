package pieces

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ResolveSlot looks up a canonical one-based slot reference in the batch.
func ResolveSlot(ref string, slots []string) (string, error) {
	digits, slot := strings.CutPrefix(ref, "#")
	n, err := strconv.Atoi(digits)
	if !slot || err != nil || n < 1 || n > len(slots) || strconv.Itoa(n) != digits {
		return "", fmt.Errorf("invalid task slot %q (this plan has %d tasks)", ref, len(slots))
	}
	return slots[n-1], nil
}

func ResolveSlots(refs, slots []string) ([]string, error) {
	var ids []string
	var problems []error
	for _, ref := range CleanIDs(refs) {
		if strings.HasPrefix(ref, "#") {
			id, err := ResolveSlot(ref, slots)
			if err != nil {
				problems = append(problems, fmt.Errorf("after: %w", err))
				continue
			}
			ref = id
		}
		ids = append(ids, ref)
	}
	return CleanIDs(ids), errors.Join(problems...)
}

// Order visits batch prerequisites before their dependents without changing the
// plan's slot order. Edges to to-dos outside the batch do not affect creation order.
func Order(slots []string, after [][]string) ([]int, []error) {
	index := make(map[string]int, len(slots))
	for i, id := range slots {
		index[id] = i
	}
	var order, path []int
	var problems []error
	visited := make([]bool, len(slots))
	var visit func(int)
	visit = func(i int) {
		if visited[i] {
			return
		}
		path = append(path, i)
		for _, id := range after[i] {
			j, inBatch := index[id]
			if !inBatch {
				continue
			}
			switch {
			case i == j:
				problems = append(problems, fmt.Errorf("task %d: after cannot reference itself (#%d)", i+1, i+1))
			case slices.Contains(path, j):
				cycle := append(slices.Clone(path[slices.Index(path, j):]), j)
				var names []string
				for _, k := range cycle {
					names = append(names, fmt.Sprintf("#%d", k+1))
				}
				problems = append(problems, proto.RefuseWork(proto.WorkErrorDependencyCycle, fmt.Errorf("task %d: after dependency cycle %s", i+1, strings.Join(names, " -> "))))
			default:
				visit(j)
			}
		}
		path = path[:len(path)-1]
		visited[i] = true
		order = append(order, i)
	}
	for i := range slots {
		visit(i)
	}
	return order, problems
}
