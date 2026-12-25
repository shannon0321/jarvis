package planwire

import (
	"errors"
	"strings"
	"testing"
)

func TestRejectedFormatsAndUnwrapsValidationProblems(t *testing.T) {
	t.Parallel()
	if err := Rejected(nil); err != nil {
		t.Fatalf("empty problems returned %v", err)
	}
	first, second := errors.New("task 1: missing prompt"), errors.New("task 2: bad machine")
	err := Rejected([]error{first, second})
	if err == nil || !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("unwrap failed: %v", err)
	}
	if !strings.Contains(err.Error(), "Task plan rejected (written=false). Nothing was written.\n- task 1: missing prompt\n- task 2: bad machine") {
		t.Fatalf("unexpected message: %s", err)
	}
}
