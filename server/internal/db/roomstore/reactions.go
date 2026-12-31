package roomstore

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// Replacing the revision moves the key to the end of the change stream. Only
// numbered messages in this room can receive reactions, including from a peer.
func putReaction(ctx context.Context, tx *db.Tx, room string, a assistantwire.RoomReaction) (bool, error) {
	res, err := tx.Exec(ctx, `INSERT INTO room_reactions (room_id,target_id,side_id,emoji,active)
 SELECT room_id,id,$3,$4,$5 FROM room_lines
 WHERE room_id=$1 AND id=$2 AND seq IS NOT NULL AND kind='said'
 ON CONFLICT(target_id,side_id,emoji) DO UPDATE SET active=excluded.active, revision=excluded.revision
 WHERE active<>excluded.active`, room, a.TargetID, a.Actor, a.Emoji, a.Active)
	return err == nil && res.RowsAffected() > 0, err
}

// ApplyReactions commits a peer's cursor together with its changes. A late
// response can't resurrect a removal, even after a manager restart.
// An empty peer denotes a local write.
func (s Store) ApplyReactions(ctx context.Context, room, peer string, changes []assistantwire.RoomReaction) (bool, error) {
	changed := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		var have int64
		if peer != "" {
			if err := tx.QueryRow(ctx, `SELECT reaction_have FROM room_people WHERE room_id=$1 AND side_id=$2`, room, peer).Scan(&have); err != nil {
				return err
			}
		}
		for _, a := range changes {
			if peer != "" && a.Revision <= have {
				continue
			}
			did, err := putReaction(ctx, tx, room, a)
			if err != nil {
				return err
			}
			changed = changed || did
			have = a.Revision
		}
		if peer != "" {
			_, err := tx.Exec(ctx, `UPDATE room_people SET reaction_have=$3 WHERE room_id=$1 AND side_id=$2 AND reaction_have<$3`, room, peer, have)
			return err
		}
		return nil
	})
	return changed, err
}

// ReactionChanges is an ordered prefix. Never skip past a target the other side
// has yet to receive. Members send only their own changes, hosts relay to others.
func (s Store) ReactionChanges(ctx context.Context, room, me, them string, host bool, after, through int64, limit int) ([]assistantwire.RoomReaction, error) {
	rows, err := s.db.Query(ctx, `SELECT a.revision,a.target_id,a.side_id,a.emoji,a.active,l.seq
 FROM room_reactions a JOIN room_lines l ON l.id=a.target_id
 WHERE a.room_id=$1 AND a.revision>$2 AND a.side_id<>$3 AND ($4 OR a.side_id=$5)
 ORDER BY a.revision LIMIT $6`, room, after, them, host, me, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []assistantwire.RoomReaction
	for rows.Next() {
		var a assistantwire.RoomReaction
		var seq int64
		if err := rows.Scan(&a.Revision, &a.TargetID, &a.Actor, &a.Emoji, &a.Active, &seq); err != nil {
			return nil, err
		}
		if host && seq > through {
			break
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
