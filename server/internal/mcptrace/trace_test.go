package mcptrace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestACallRecordsItsToolLockTimesAndOutcome(t *testing.T) {
	t.Parallel()
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	ctx, manager := Start(t.Context(), logf, "manager", "knowledge_patch", "synthetic-call")
	inner, engine := Start(ctx, logf, "knowledge", "knowledge_patch", "")
	LockWait(inner, 40*time.Millisecond)
	LockHold(inner, 7*time.Millisecond)
	engine("busy")
	manager("error")

	if len(lines) != 4 {
		t.Fatalf("lines: %v", lines)
	}
	for i, want := range []string{"component=knowledge", "component=manager"} {
		line := lines[2+i]
		for _, field := range []string{want, "tool=knowledge_patch", "phase=completed", "lock_wait_ms=40", "lock_hold_ms=7", "trace=" + strings.Fields(lines[0])[1][len("trace="):]} {
			if !strings.Contains(line, field) {
				t.Errorf("%q lacks %q", line, field)
			}
		}
	}
	if !strings.HasSuffix(lines[2], "outcome=busy") || !strings.HasSuffix(lines[3], "outcome=error") {
		t.Fatalf("outcomes: %v", lines[2:])
	}
}

func TestACallWithoutAnIDIsNotRecordedAndAToolNameCannotForgeFields(t *testing.T) {
	t.Parallel()
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	ctx, done := Start(t.Context(), logf, "node", "search", "")
	LockWait(ctx, time.Second)
	done("ok")
	if len(lines) != 0 || Traced(ctx) {
		t.Fatalf("recorded: %v", lines)
	}
	_, done = Start(t.Context(), logf, "node", "x outcome=ok\n", "synthetic-call")
	done("ok")
	if !strings.Contains(lines[0], " tool=other ") || strings.Contains(lines[0], "\n") {
		t.Fatalf("forged: %q", lines[0])
	}
	if strings.Contains(lines[1], "lock_") {
		t.Fatalf("a call that measured no lock reported one: %q", lines[1])
	}
}

func TestOutcomeTellsACancelledCallFromAFailedOne(t *testing.T) {
	t.Parallel()
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		err  error
		want string
	}{
		{t.Context(), nil, "ok"},
		{t.Context(), errors.New("broken"), "error"},
		{t.Context(), Result(true), "error"},
		{t.Context(), Result(false), "ok"},
		{gone, Result(true), "cancelled"},
		{t.Context(), context.DeadlineExceeded, "timeout"},
	} {
		if got := Outcome(tc.ctx, tc.err); got != tc.want {
			t.Errorf("Outcome(%v) = %s, want %s", tc.err, got, tc.want)
		}
	}
}
