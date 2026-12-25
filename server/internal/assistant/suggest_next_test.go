package assistant

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSuggestionRisky(t *testing.T) {
	for _, c := range []struct {
		text  string
		risky bool
	}{
		{"Fix both", false},
		{"Do 1 and 3", false},
		{"继续", false},
		{"Yes, go ahead", false},
		{"Make it shorter", false},
		{"Delete the old branch", true},
		{"push it", true},
		{"Deploy to staging", true},
		{"发布吧", true},
		{"Send the reply", true},
		{"run `make test`", true},
		{"git reset --hard", true},
		{"rm -rf build", true},
		{"Docker compose up", true},
		{"运行npm test", true},
		{"Open ~/Downloads/report.pdf", true},
		{"Look at src/app/main.go", true},
		{"Check /etc/hosts/", true},
		{"See https://example.com/x", true},
		{"Try example.com", true},
		{"Use sk-abcdef123456789", true},
		{"The token is a8f3k29dk3l2m4n5b6v7c8x9z0q1", true},
	} {
		if got := suggestionRisky(c.text); got != c.risky {
			t.Errorf("%q: risky=%v, want %v", c.text, got, c.risky)
		}
	}
}

// A risky suggestion supplied natively by a terminal runtime is marked fill-only.
func TestDecorateSuggestionMarksRisky(t *testing.T) {
	sess := proto.Session{SessionID: "cl1", Agent: "claude", PaneID: "p1", Suggestion: "push to main"}
	decorateSuggestion(&sess)
	if !sess.SuggestionRisky {
		t.Fatal("not risky")
	}
	safe := proto.Session{SessionID: "cl2", Agent: "claude", PaneID: "p2", Suggestion: "Fix both"}
	decorateSuggestion(&safe)
	if safe.SuggestionRisky {
		t.Fatal("safe suggestion marked risky")
	}
}
