package ownerattention

import "github.com/shannon0321/jarvis/server/internal/assistantwire"

// EmissionEvent is the availability record's work event for one owner-facing push: its kind, its attention and the
// level it went out at, so the volume of each can be read later (the manager's work events).
const EmissionEvent = "owner_emission"

// Level is the push level an emission of attention may go out at, given the level it was made with (assistantwire's
// P0, P1, P2; "" lets the hub derive one from its kind): an fyi never interrupts, so its P0 becomes P1, which the hub's
// low-distraction mode holds for the briefing as it holds conclusions. Every other level is kept.
func Level(attention, level string) string {
	if attention == assistantwire.AttentionFYI && level == assistantwire.LevelP0 {
		return assistantwire.LevelP1
	}
	return level
}

// Emission is the detail of an EmissionEvent: the push's kind, attention ("" when its maker named none) and level.
func Emission(kind, attention, level string) map[string]any {
	return map[string]any{"kind": kind, "attention": attention, "level": level}
}
