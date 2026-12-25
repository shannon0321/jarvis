package ownerattention

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Only decide and verify interrupt: an fyi push made at P0 goes out at P1, which low-distraction mode holds.
func TestOnlyDecideAndVerifyInterrupt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		attention, level, want string
	}{
		{assistantwire.AttentionDecide, assistantwire.LevelP0, assistantwire.LevelP0},
		{assistantwire.AttentionVerify, assistantwire.LevelP0, assistantwire.LevelP0},
		{assistantwire.AttentionFYI, assistantwire.LevelP0, assistantwire.LevelP1},
		{assistantwire.AttentionFYI, assistantwire.LevelP2, assistantwire.LevelP2},
		{assistantwire.AttentionFYI, "", ""},
		{"", assistantwire.LevelP0, assistantwire.LevelP0},
	} {
		if got := Level(c.attention, c.level); got != c.want {
			t.Errorf("Level(%q, %q) = %q, want %q", c.attention, c.level, got, c.want)
		}
	}
	if d := Emission(assistantwire.NotifyDone, assistantwire.AttentionFYI, assistantwire.LevelP2); d["kind"] != assistantwire.NotifyDone ||
		d["attention"] != assistantwire.AttentionFYI || d["level"] != assistantwire.LevelP2 {
		t.Errorf("emission detail %v", d)
	}
}
