package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentsdisplay"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestHerdrSessionDisplayNames(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	ctx := context.Background()
	row := proto.Session{SessionID: "s1", Title: "CLI session name", SpaceKind: "herdr", SlotID: "w1:t1", SlotName: "Export work",
		State: proto.StateWorking, Status: proto.StatusWorking, UpdatedAt: time.Now()}
	for _, tc := range []struct {
		name, title, tab, primary, secondary string
		on                                   bool
	}{
		{"off", row.Title, row.SlotName, row.Title, "", false},
		{"on", row.Title, row.SlotName, row.SlotName, row.Title, true},
		{"next inventory", row.Title, "Owner's new name", "Owner's new name", row.Title, true},
		{"prompt with path", "user@host: /workspace", row.SlotName, row.SlotName, "", false},
		{"prompt without space", "user@host:~/workspace", row.SlotName, row.SlotName, "", false},
		{"empty title", "", row.SlotName, row.SlotName, "", false},
		{"no tab", row.Title, "", row.Title, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.store().PutSetting(ctx, agentsdisplay.UseHerdrTabNameKey, tc.on); err != nil {
				t.Fatal(err)
			}
			c := row
			c.Title, c.SlotName = tc.title, tc.tab
			gotPrimary, gotSecondary := sessionDisplayNames(c, s.useHerdrTabName(ctx))
			if gotPrimary != tc.primary || gotSecondary != tc.secondary {
				t.Fatalf("sessionDisplayNames() = (%q, %q), want (%q, %q)", gotPrimary, gotSecondary, tc.primary, tc.secondary)
			}
		})
	}
}
