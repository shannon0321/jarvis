package agentguard

import (
	"context"
	"testing"
)

func TestRoutedFeedTarget(t *testing.T) {
	cases := []struct {
		name       string
		origin     string
		supervisor string
		explicit   string
		observer   string
		want       string
	}{
		{
			name:       "leader observer overrides origin so leader sends never leak into main",
			origin:     "main-conv",
			supervisor: "main-conv",
			observer:   "leader:box/agy-leader1",
			want:       "leader:box/agy-leader1",
		},
		{
			name:       "explicit conversation overrides origin",
			origin:     "main-conv",
			supervisor: "main-conv",
			explicit:   "bg-supervisor",
			want:       "bg-supervisor",
		},
		{
			name:       "non-origin supervisor keeps routed entry off origin",
			origin:     "main-conv",
			supervisor: "leader:box/agy-leader1",
			want:       "leader:box/agy-leader1",
		},
		{
			name:       "origin self stays on origin",
			origin:     "main-conv",
			supervisor: "main-conv",
			explicit:   "main-conv",
			want:       "main-conv",
		},
		{
			name:   "empty supervisor and caller keeps origin",
			origin: "main-conv",
			want:   "main-conv",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RoutedFeedTarget(tc.origin, tc.supervisor, tc.explicit, tc.observer); got != tc.want {
				t.Fatalf("RoutedFeedTarget(%q,%q,%q,%q) = %q, want %q", tc.origin, tc.supervisor, tc.explicit, tc.observer, got, tc.want)
			}
		})
	}
}

func TestWithFeedConversation(t *testing.T) {
	ctx := context.Background()
	if got := FeedConversationOf(ctx); got != "" {
		t.Fatalf("empty ctx = %q, want empty", got)
	}
	if got := FeedConversationOf(WithFeedConversation(ctx, "  ")); got != "" {
		t.Fatalf("blank ctx = %q, want empty", got)
	}
	if got := FeedConversationOf(WithFeedConversation(ctx, " bg-conv ")); got != "bg-conv" {
		t.Fatalf("set ctx = %q, want bg-conv", got)
	}
}
