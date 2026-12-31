package managerstore

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/db"
)

func (d *Store) SetConversationReaction(ctx context.Context, chat, target, emoji string, active bool) (bool, error) {
	query := `DELETE FROM conversation_reactions WHERE chat=$1 AND target_id=$2 AND emoji=$3`
	if active {
		query = `INSERT INTO conversation_reactions (chat,target_id,emoji) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
	}
	res, err := d.Exec(ctx, query, chat, target, emoji)
	return err == nil && res.RowsAffected() > 0, err
}

type Reaction struct{ Chat, Target, Emoji, Actor string }

// ActiveReactions returns each message's memberships together in stable order for row sync.
func (d *Store) ActiveReactions(ctx context.Context) ([]Reaction, error) {
	rows, err := d.Query(ctx, `SELECT chat, target_id, emoji, 'me' AS actor FROM conversation_reactions
      UNION ALL SELECT room_id, target_id, emoji, side_id FROM room_reactions WHERE active
      ORDER BY 1,2,3,4`)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (Reaction, error) {
		var a Reaction
		err := r.Scan(&a.Chat, &a.Target, &a.Emoji, &a.Actor)
		return a, err
	})
}
