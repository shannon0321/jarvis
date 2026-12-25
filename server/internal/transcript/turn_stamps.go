package transcript

import (
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The visibilities Persona stamps on a turn (assistant/quietturn, the TurnLedger).
const (
	TurnShown    = "shown"
	TurnArchived = "archived"
)

// WithTurnStamps puts the manager's stamps on items: stamps are turn id to visibility. An item whose message source
// carries a stamped turn id starts that turn: it gets Item.TurnVisibility, and until the next input the turn's work
// folds and items of a supervision turn take the stamp's word on whether anything in them reached the owner
// (Fold.SupervisionUser, Item.SupervisionUser): shown is true, archived is false. Any other turn's stamp is shown
// whatever happened in it, which says nothing about an effect, so those turns keep what the fold found. The fold is made on the node before the stamp is known, so
// the override is applied here, after it, by whoever holds the stamps; the readers (Web, HasUserVisibleAction,
// RoutineConversationReply) then agree without parsing tool calls. A turn without a stamp is left to that parsing.
func WithTurnStamps(items []proto.Item, stamps map[string]string) []proto.Item {
	if len(stamps) == 0 {
		return items
	}
	current := ""
	for i := range items {
		it := &items[i]
		if it.Role == "user" && it.ToolUseID == "" && (it.Kind == proto.KindText || it.Kind == proto.KindImage) {
			current = ""
			src := it.Source
			if src == nil {
				src = prompts.ItemSource(*it)
			}
			if src != nil && src.TurnID != "" {
				if v := stamps[src.TurnID]; v == TurnShown || v == TurnArchived {
					it.TurnVisibility = v
					if src.Kind == proto.SourceSupervision {
						current = v
					}
				}
			}
			continue
		}
		if current == "" {
			continue
		}
		visible := current == TurnShown
		if it.Fold != nil && it.Fold.SupervisionUser != visible {
			f := *it.Fold // the fold may be shared with a cache
			f.SupervisionUser = visible
			it.Fold = &f
		}
		if it.SupervisionUser && !visible {
			it.SupervisionUser = false
		}
	}
	return items
}

// stampedVisible reads the stamp of the turn items[from] starts: whether anything in it reached the owner. ok is false
// when that item carries no stamp.
func stampedVisible(item proto.Item) (visible, ok bool) {
	if src := prompts.ItemSource(item); src == nil || src.Kind != proto.SourceSupervision {
		return false, false // only a supervision turn's stamp says whether something reached the owner
	}
	switch item.TurnVisibility {
	case TurnShown:
		return true, true
	case TurnArchived:
		return false, true
	}
	return false, false
}
