package inbox

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// Only direct chats are exempt from the done-event count cap. Every other candidate filter still applies.
func TestInboxGroupEventsDoneDMCountCap(t *testing.T) {
	tests := []struct {
		name   string
		kind   string
		tier   string
		count  int
		done   bool
		merged bool
		want   bool
	}{
		{name: "done direct at cap", kind: KindDM, tier: TierFYI, count: 50, done: true, want: true},
		{name: "done direct above cap", kind: KindDM, tier: TierFYI, count: 50 + 25, done: true, want: true},
		{name: "done group at cap", kind: KindGroup, tier: TierFYI, count: 50, done: true},
		{name: "done mention above cap", kind: KindMention, tier: TierFYI, count: 50 + 25, done: true},
		{name: "done bot above cap", kind: KindBot, tier: TierFYI, count: 50 + 25, done: true},
		{name: "done unspecified kind above cap", tier: TierFYI, count: 50 + 25, done: true},
		{name: "done direct noise above cap", kind: KindDM, tier: TierNoise, count: 50 + 25, done: true},
		{name: "open direct above cap", kind: KindDM, tier: TierFYI, count: 50 + 25, want: true},
		{name: "merged done direct above cap", kind: KindDM, tier: TierFYI, count: 50 + 25, done: true, merged: true},
		{name: "merged open direct above cap", kind: KindDM, tier: TierFYI, count: 50 + 25, merged: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := admitHub(t, nil)
			addGroupCandidate(h, "candidate", "Example", time.Now().Add(-time.Hour), tc.done)
			it := h.items["candidate"]
			it.Kind, it.Tier, it.Count = tc.kind, tc.tier, tc.count
			if tc.merged {
				it.MergedInto = "survivor"
			}

			ids := groupCandidateIDs(h.groupEvents("lark", "chat:F1", ""))
			if got := slices.Contains(ids, "candidate"); got != tc.want {
				t.Fatalf("candidate listed = %v, want %v; candidates %v", got, tc.want, ids)
			}
		})
	}
}

// High-count direct-chat events fill the existing independent done quota, without extending its window or size.
func TestInboxGroupEventsDoneDMCountCapKeepsLimits(t *testing.T) {
	h, _ := admitHub(t, nil)
	now := time.Now()
	want := make([]string, 0, 10+6)
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("open-%02d", i)
		addGroupCandidate(h, id, "Example", now.Add(-time.Duration(i)*time.Minute), false)
		it := h.items[id]
		it.Kind, it.Count = KindDM, 50+i
		want = append(want, id)
	}
	for i := 0; i < 6+1; i++ {
		id := fmt.Sprintf("done-%02d", i)
		at := now.Add(-time.Hour - time.Duration(i)*time.Minute)
		addGroupCandidate(h, id, "Example", at, true)
		it := h.items[id]
		it.Kind, it.Count = KindDM, 50+i
		if i < 6 {
			want = append(want, id)
		}
	}
	addGroupCandidate(h, "stale", "Example", now, true)
	stale := h.items["stale"]
	stale.Kind, stale.Count = KindDM, 50
	stale.UpdatedAt = now.Add(time.Minute) // Activity cannot retain an event whose filing is outside the window.
	doneAt := now.Add(-(3 * 24 * time.Hour) - time.Hour)
	stale.DoneAt = &doneAt

	got := groupCandidateIDs(h.groupEvents("lark", "chat:F1", ""))
	if !slices.Equal(got, want) {
		t.Fatalf("candidates %v, want %v", got, want)
	}
}

// The direct-chat fallback rewrite uses the same candidates and reopens a recent done event at the count cap.
func TestInboxGroupDMFallbackNewReopensDoneAtCountCap(t *testing.T) {
	g, h, open, done := groupDMJoinFixture(t, connector.GroupFallbackResult{})
	now := time.Now()
	open.UpdatedAt = now.Add(-time.Hour)
	done.UpdatedAt = now.Add(-30 * time.Minute)
	doneAt := done.UpdatedAt
	done.DoneAt, done.Count, done.Read = &doneAt, 50, true
	done.Summary, done.Reason, done.TriagedBy = "Original summary", "Original reason", "model"
	title := done.Title

	candidates := groupCandidateIDs(h.groupEvents("lark", "chat:F1", ""))
	if !slices.Contains(candidates, done.ID) {
		t.Fatalf("done direct-chat candidate %s is missing: %v", done.ID, candidates)
	}
	plan := &Grouping{Candidates: candidates, Events: []Assignment{{
		Messages: []string{"m1060", "m1061"}, Title: "Structural title", Tier: TierAction,
	}}}
	h.WriteGrouping(context.Background(), sourceOf(g), *g.batch, plan)

	if len(plan.Events) != 1 || plan.Events[0].Existing != done.ID || !plan.Events[0].DMJoined {
		t.Fatalf("rewritten plan %+v", plan)
	}
	if len(g.appends) != 1 || g.appends[0].Event != done.ID ||
		!slices.Equal(g.appends[0].Messages, []string{"m1060", "m1061"}) {
		t.Fatalf("appends %+v", g.appends)
	}
	if !done.open() || done.DoneBy != "" || done.Read || done.Title != title || done.Summary != "Original summary" ||
		done.Tier != TierAction || done.TriagedBy != "model" || done.Count != 50+2 || done.Last != "1061" {
		t.Fatalf("reopened event %+v", done)
	}
	kinds := chainKinds(done)
	if len(kinds) < 2 || kinds[0] != ChainReceived || kinds[1] != ChainReopened {
		t.Fatalf("chain %v", kinds)
	}
	if open.Count != 1 || open.Last != "1051" || len(h.items) != 2 || h.items["lark:F1:1060"] != nil {
		t.Fatalf("the fallback rewrite touched another event: open %+v, items %v", open, h.items)
	}
}
