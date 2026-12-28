package supervision

import (
	"strings"
	"sync"
	"testing"
)

func waiting(todo, kind, key string) Signal { return Signal{Todo: todo, Kind: kind, Key: key} }

func title(id string) string { return "Title of " + id }

// Each report queued for a conversation is named once while it waits; a routine one is not named; one that left the
// queue is forgotten, so the next stretch of the same to-do is named again.
func TestEachWaitingReportIsNamedOnceWhileItWaits(t *testing.T) {
	t.Parallel()
	var p Pointers
	queued := []Signal{waiting("todo_a", "worker_stopped", "1"), waiting("todo_b", "check_due", "c"), waiting("todo_c", "accepted", "a")}
	first := p.Notice("main", queued, title)
	if !strings.HasPrefix(first, "[New] 2 supervision report(s)") || !strings.Contains(first, "todo_a") || !strings.Contains(first, "todo_c") ||
		strings.Contains(first, "todo_b") || !strings.Contains(first, `"Title of todo_a"`) {
		t.Fatalf("first notice = %q", first)
	}
	if again := p.Notice("main", queued, title); again != "" {
		t.Fatalf("a report was named twice: %q", again)
	}
	if other := p.Notice("side", queued, title); other == "" {
		t.Fatal("another conversation was not told of its own queue")
	}
	if gone := p.Notice("main", nil, title); gone != "" {
		t.Fatalf("an empty queue named %q", gone)
	}
	if next := p.Notice("main", []Signal{waiting("todo_a", "worker_stopped", "1")}, title); !strings.Contains(next, "todo_a") {
		t.Fatalf("a report queued again after it left was not named: %q", next)
	}
}

// One result names at most PointerMost reports; the next one names the rest.
func TestANoticeNamesAFewReportsAndTheNextOneTheRest(t *testing.T) {
	t.Parallel()
	var p Pointers
	var queued []Signal
	for _, id := range []string{"todo_1", "todo_2", "todo_3", "todo_4", "todo_5"} {
		queued = append(queued, waiting(id, "worker_input", "q"))
	}
	if first := p.Notice("main", queued, title); !strings.HasPrefix(first, "[New] 3 ") || strings.Contains(first, "todo_4") {
		t.Fatalf("first notice = %q", first)
	}
	if rest := p.Notice("main", queued, title); !strings.HasPrefix(rest, "[New] 2 ") || !strings.Contains(rest, "todo_4") || !strings.Contains(rest, "todo_5") {
		t.Fatalf("second notice = %q", rest)
	}
}

// Parallel tool calls of one turn never name the same report twice.
func TestParallelToolResultsNameEachReportOnce(t *testing.T) {
	t.Parallel()
	var p Pointers
	queued := []Signal{waiting("todo_a", "worker_stopped", "1"), waiting("todo_b", "accepted", "2")}
	var mu sync.Mutex
	named := map[string]int{}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			line := p.Notice("main", queued, title)
			mu.Lock()
			defer mu.Unlock()
			for _, id := range []string{"todo_a", "todo_b"} {
				if strings.Contains(line, id) {
					named[id]++
				}
			}
		})
	}
	wg.Wait()
	if named["todo_a"] != 1 || named["todo_b"] != 1 {
		t.Fatalf("reports named %v times, want once each", named)
	}
}

// A task that nothing moves is named as that: none of its workers failed.
func TestAStalledTaskIsNotNamedAsAFailedWorker(t *testing.T) {
	t.Parallel()
	var p Pointers
	stalled, failed := waiting("todo_a", "worker_fault", "s"), waiting("todo_b", "worker_fault", "f")
	stalled.FaultKind, failed.FaultKind = FaultTaskStalled, "turn_error"
	if line := p.Notice("main", []Signal{stalled, failed}, title); !strings.Contains(line, `"Title of todo_a" stands still;`) ||
		!strings.Contains(line, `"Title of todo_b" has a worker that failed`) {
		t.Fatalf("notice = %q", line)
	}
}
