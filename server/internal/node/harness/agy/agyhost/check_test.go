package agyhost

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestModelCheckNeedsLiveRowsAndNeverForwardsOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line        string
		err, cancel error
		kind        string
		ok          bool
	}{
		{"model-one\tExample", nil, nil, "", true},
		{"", nil, nil, "", false},
		{"HTTP 409 not_logged_in", errors.New("exit status 1"), nil, "not_logged_in", false},
		{"502 from localhost", errors.New("exit status 1"), nil, "", false}, // words alone name no class
		{"", os.ErrNotExist, nil, "launcher_binary_missing", false},
		{"", nil, context.DeadlineExceeded, "timeout", false},
	} {
		got := modelCheck(tc.cancel, tc.err, tc.line, "private output")
		if got.OK != tc.ok || got.Kind != tc.kind || strings.Contains(got.Error, "private") {
			t.Fatal(got)
		}
	}
}
