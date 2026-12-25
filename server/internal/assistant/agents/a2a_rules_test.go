package agents

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// standingRules hands out one rule to a new peer, and records who heard.
type standingRules struct {
	mu    sync.Mutex
	asked []string // repo of each brief
	heard []Ref
}

func (r *standingRules) Brief(_ context.Context, _, _, repo, title, prompt string) (string, func(Ref)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, repo+": "+title+": "+prompt)
	return "Rule for the peer.", func(ref Ref) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.heard = append(r.heard, ref)
	}
}

func TestAPeerIsBriefedWithTheOwnersRules(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	rules := &standingRules{}
	s.standing = rules
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"title": "Parser", "prompt": "Review the parser.", "launcher": "codex", "repo": "persona"})
	starts := h.started()
	prompt, _ := starts[len(starts)-1]["prompt"].(string)
	if !strings.HasPrefix(prompt, "<persona-context kind=\"conversation-role\">\nRule for the peer.\n</persona-context>") ||
		!strings.HasSuffix(prompt, "\n\nReview the parser.") {
		t.Fatalf("first message:\n%s", prompt)
	}
	rules.mu.Lock()
	asked, heard := append([]string(nil), rules.asked...), append([]Ref(nil), rules.heard...)
	rules.mu.Unlock()
	if len(asked) != 1 || asked[0] != "persona: Parser: Review the parser." || len(heard) != 1 || heard[0] != out.Ref {
		t.Fatalf("asked %q, heard %+v, started %+v", asked, heard, out.Ref)
	}
}
