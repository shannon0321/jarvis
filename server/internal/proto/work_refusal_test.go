package proto

import (
	"errors"
	"fmt"
	"testing"
)

func TestWorkRefusalCodeReadsTheCodeThroughWrappingAndRanksAPlansProblems(t *testing.T) {
	if got := WorkRefusalCode(errors.New("the current leader is still running")); got != "" {
		t.Fatalf("an uncoded error: %q", got)
	}
	if RefuseWork(WorkErrorLeaderBusy, nil) != nil {
		t.Fatal("no error is no refusal")
	}
	busy := RefuseWork(WorkErrorLeaderBusy, errors.New("the current leader is still running"))
	if got := WorkRefusalCode(fmt.Errorf("task 1: %w; nothing was sent", busy)); got != WorkErrorLeaderBusy || busy.Error() != "the current leader is still running" {
		t.Fatalf("wrapped: %q, text %q", got, busy)
	}
	plan := errors.Join(
		fmt.Errorf("task 1: %w", RefuseWork(WorkErrorInvalidArguments, errors.New("missing required \"prompt\""))),
		errors.New("task 2: something uncoded"),
		fmt.Errorf("task 3: %w", RefuseWork(WorkErrorTooLong, errors.New("should be at most 120 characters"))),
	)
	if got := WorkRefusalCode(plan); got != WorkErrorTooLong {
		t.Fatalf("a plan's problems: %q, want the length first", got)
	}
}
