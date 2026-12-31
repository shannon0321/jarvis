package managerstore

import (
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// DispatchConversationPreparation grants exactly one caller the reserved start.
// A new attempt is possible only after the node fenced the original grant.
func (d *Store) DispatchConversationPreparation(ctx context.Context, machine, session, operation, dispatch string) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE conversation_switches SET dispatch_id=$4 WHERE logical_machine=$1 AND logical_session=$2 AND operation_id=$3 AND phase='preparing' AND start_claimed AND dispatch_id=''`, machine, session, operation, dispatch)
	return tag.RowsAffected() == 1, err
}

func (d *Store) ReleaseConversationPreparation(ctx context.Context, machine, session, operation, dispatch string) error {
	_, err := d.Exec(ctx, `UPDATE conversation_switches SET dispatch_id='',phase='preparing' WHERE logical_machine=$1 AND logical_session=$2 AND operation_id=$3 AND dispatch_id=$4 AND phase IN ('preparing','in_doubt') AND target_segment IS NULL`, machine, session, operation, dispatch)
	return err
}

func (d *Store) DispatchConversationInput(ctx context.Context, machine, session, id string, epoch int64, dispatch string) (bool, error) {
	tag, err := d.Exec(ctx, `UPDATE conversation_inputs SET dispatch_id=$5 WHERE logical_machine=$1 AND logical_session=$2 AND client_msg_id=$3 AND epoch=$4 AND state='sending' AND dispatch_id=''`, machine, session, id, epoch, dispatch)
	return tag.RowsAffected() == 1, err
}

// ObserveConversationInput records admission separately from native application.
// The dispatcher's next read can finish a receipt even if the Manager stopped
// before settling the corresponding switch and discarding the payload.
func (d *Store) ObserveConversationInput(ctx context.Context, machine, session, id string, epoch int64, applied bool) error {
	_, err := d.Exec(ctx, `UPDATE conversation_inputs SET accepted_at=coalesce(accepted_at,persona_now()),
 applied_at=CASE WHEN $5 THEN coalesce(applied_at,persona_now()) ELSE applied_at END
 WHERE logical_machine=$1 AND logical_session=$2 AND client_msg_id=$3 AND epoch=$4 AND state IN ('sending','in_doubt') AND dispatch_id<>''`, machine, session, id, epoch, applied)
	return err
}

// ConversationInputState is the source relay's receipt lookup. Its stable ID
// survives rendering changes and the removal of a settled input's payload.
func (d *Store) ConversationInputState(ctx context.Context, machine, session, id string) (string, error) {
	var state string
	err := d.QueryRow(ctx, `SELECT state FROM conversation_inputs WHERE logical_machine=$1 AND logical_session=$2 AND client_msg_id=$3`, machine, session, id).Scan(&state)
	if errors.Is(err, db.ErrNoRows) {
		return "", nil
	}
	return state, err
}
