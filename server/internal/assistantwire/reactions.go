package assistantwire

const (
	ConversationReactionRoute = "PUT /api/v1/assistant/reactions"
	RoomReactionRoute         = "PUT /api/v1/rooms/{id}/reactions"
)

func init() { Routes = append(Routes, ConversationReactionRoute, RoomReactionRoute) }

// ReactionPut sets membership explicitly so retrying a request never flips it back.
type ReactionPut struct {
	Chat     string `json:"chat,omitempty"` // private conversation address, absent for rooms
	TargetID string `json:"target_id"`
	Emoji    string `json:"emoji"`
	Action   string `json:"action"` // add or remove
}

func ReactionEmoji(emoji string) bool {
	switch emoji {
	case "👍", "✅", "❤️", "😂", "👀", "🔥":
		return true
	}
	return false
}

func (p ReactionPut) Valid() bool {
	return ReactionEmoji(p.Emoji) && (p.Action == "add" || p.Action == "remove")
}

// RoomReaction is a peer's latest change to one membership, independently of line numbers.
type RoomReaction struct {
	Revision int64  `json:"revision"`
	TargetID string `json:"target_id"`
	Actor    string `json:"actor"`
	Emoji    string `json:"emoji"`
	Active   bool   `json:"active"`
}

// ReactionRow is the active set for a message. Actors are room side IDs or "me" in a private chat.
type ReactionRow struct {
	Reactions []ReactionGroup `json:"reactions"`
}

type ReactionGroup struct {
	Emoji  string   `json:"emoji"`
	Actors []string `json:"actors"`
}
