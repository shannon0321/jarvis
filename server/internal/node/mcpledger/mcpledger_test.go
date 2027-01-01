package mcpledger

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const attempt = "0f1e2d3c-4b5a-4987-8a6b-5c4d3e2f1a0b"

func answer(text string) func(bool) (proto.ToolResult, error) {
	return func(bool) (proto.ToolResult, error) { return proto.TextResult(text, false), nil }
}

// A repeat of an attempt while it runs, or right after, gets the one result: the call runs once.
func TestRepeatOfAnAttemptRunsOnce(t *testing.T) {
	l := New(func() string { return t.TempDir() })
	var runs atomic.Int32
	release := make(chan struct{})
	call := func(bool) (proto.ToolResult, error) {
		runs.Add(1)
		<-release
		return proto.TextResult("done", false), nil
	}
	var wg sync.WaitGroup
	results := make([]proto.ToolResult, 3)
	for i := range results {
		wg.Go(func() { results[i], _ = l.Do(t.Context(), attempt, i > 0, call) })
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("the call ran %d times", runs.Load())
	}
	for _, r := range results {
		if r.IsError || r.Content[0].Text != "done" {
			t.Fatalf("a repeat got %+v", r)
		}
	}
}

// The answer is in the journal before the client has it: a host that ends between the answer and the reply leaves it
// to the next host, which answers the repeat from it without asking the manager again.
func TestNextHostAnswersFromTheJournal(t *testing.T) {
	dir := t.TempDir()
	first := New(func() string { return dir })
	if r, err := first.Do(context.Background(), attempt, false, answer("ran once")); err != nil || r.Content[0].Text != "ran once" {
		t.Fatalf("first: %+v %v", r, err)
	}
	next := New(func() string { return dir }) // the host after a swap or a crash
	r, err := next.Do(context.Background(), attempt, true, func(bool) (proto.ToolResult, error) {
		t.Fatal("the next host asked the manager again for an answered call")
		return proto.ToolResult{}, nil
	})
	if err != nil || r.Content[0].Text != "ran once" {
		t.Fatalf("repeat: %+v %v", r, err)
	}
}

// A call out when its host ended leaves an empty journal: the next host sends the repeat on marked prior. A fresh
// attempt is not prior.
func TestEmptyJournalMarksTheRepeatPrior(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, attempt), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := New(func() string { return dir })
	var prior bool
	_, _ = l.Do(context.Background(), attempt, true, func(p bool) (proto.ToolResult, error) { prior = p; return proto.TextResult("", false), nil })
	if !prior {
		t.Fatal("a resumed attempt with an empty journal was not marked prior")
	}
	_, _ = l.Do(context.Background(), "1f1e2d3c-4b5a-4987-8a6b-5c4d3e2f1a0b", true, func(p bool) (proto.ToolResult, error) { prior = p; return proto.TextResult("", false), nil })
	if prior {
		t.Fatal("an attempt no host sent before was marked prior")
	}
}

// An answer lost on the way (the manager's connection went away) is no answer: it is not kept, the journal stays,
// and the client's next try is sent on again, marked prior.
func TestLostAnswerIsNotKept(t *testing.T) {
	dir := t.TempDir()
	l := New(func() string { return dir })
	if _, err := l.Do(context.Background(), attempt, false, func(bool) (proto.ToolResult, error) {
		return proto.ToolResult{}, rpc.ErrDropped
	}); !Lost(err) {
		t.Fatalf("lost answer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, attempt)); err != nil {
		t.Fatalf("the journal of a lost answer was removed: %v", err)
	}
	var prior bool
	r, err := l.Do(context.Background(), attempt, true, func(p bool) (proto.ToolResult, error) {
		prior = p
		return proto.TextResult("answered", false), nil
	})
	if err != nil || !prior || r.Content[0].Text != "answered" {
		t.Fatalf("the next try got %+v %v (prior %v)", r, err, prior)
	}
	if Lost(&rpc.Error{Code: "denied", Message: "no"}) || !Lost(errors.New("read: connection reset")) {
		t.Fatal("Lost misread an answer or a transport error")
	}
}

func TestReloadRefusalKeepsAnEarlierUncertainDispatch(t *testing.T) {
	dir := t.TempDir()
	run := func(resume, wantPrior bool, outcome error) {
		t.Helper()
		l := New(func() string { return dir })
		_, err := l.Do(t.Context(), attempt, resume, func(prior bool) (proto.ToolResult, error) {
			if prior != wantPrior {
				t.Fatalf("prior=%t, want %t", prior, wantPrior)
			}
			return proto.ToolResult{}, outcome
		})
		if !errors.Is(err, outcome) {
			t.Fatal(err)
		}
	}
	run(false, false, rpc.ErrDropped)
	run(true, true, rpc.NotSent(rpc.ErrClosed))
	run(true, true, nil)
}

// An older client sends no attempt (or one that is no token): its call runs every time, as before.
func TestCallWithoutAttemptRunsAsBefore(t *testing.T) {
	l := New(func() string { return t.TempDir() })
	var runs int
	for _, a := range []string{"", "../../etc/passwd", "short"} {
		_, _ = l.Do(context.Background(), a, true, func(bool) (proto.ToolResult, error) { runs++; return proto.TextResult("", false), nil })
	}
	if runs != 3 {
		t.Fatalf("calls without an attempt ran %d times, want 3", runs)
	}
}

func TestSweepClearsOldJournal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, attempt)
	_ = os.WriteFile(path, nil, 0o600)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, old, old)
	Sweep(dir, keepJournal)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("an old journal file was kept: %v", err)
	}
}
