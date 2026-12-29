package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidWorkspaceSnapshot is a workspace snapshot the store refuses to keep.
var ErrInvalidWorkspaceSnapshot = errors.New("invalid workspace snapshot")

const maxWorkspaceMachineIDBytes = 1024

type WorkspaceSnapshotRow struct {
	MachineID string
	Data      json.RawMessage
	UpdatedAt time.Time
}

func (d *Store) ListWorkspaceSnapshots(ctx context.Context) ([]WorkspaceSnapshotRow, error) {
	rows, err := d.Query(ctx, `SELECT machine_id, data, updated_at FROM workspace_snapshots ORDER BY machine_id`)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, func(r db.CollectableRow) (WorkspaceSnapshotRow, error) {
		var s WorkspaceSnapshotRow
		err := r.Scan(&s.MachineID, &s.Data, &s.UpdatedAt)
		return s, err
	})
}

func (d *Store) SaveWorkspaceSnapshot(ctx context.Context, machineID string, data json.RawMessage) error {
	if strings.TrimSpace(machineID) == "" || strings.TrimSpace(machineID) != machineID || len(machineID) > maxWorkspaceMachineIDBytes || !utf8.ValidString(machineID) || strings.ContainsFunc(machineID, unicode.IsControl) || len(data) > 4<<20 || !json.Valid(data) {
		return fmt.Errorf("%w", ErrInvalidWorkspaceSnapshot)
	}
	_, err := d.Exec(ctx, `INSERT INTO workspace_snapshots (machine_id, data) VALUES ($1, $2)
  ON CONFLICT (machine_id) DO UPDATE SET data = EXCLUDED.data, updated_at = persona_now()`, machineID, data)
	return err
}
