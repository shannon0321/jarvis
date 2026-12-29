package managerstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// ---- connector secrets ----

// ConnectorSecret is a connector's sealed secret; false when it has none.
func (d *Store) ConnectorSecret(ctx context.Context, connector string) (string, bool, error) {
	var sealed string
	err := d.QueryRow(ctx, `SELECT sealed FROM connector_secrets WHERE connector = $1`, connector).Scan(&sealed)
	if errors.Is(err, db.ErrNoRows) {
		return "", false, nil
	}
	return sealed, err == nil, err
}

func (d *Store) PutConnectorSecret(ctx context.Context, connector, sealed string) error {
	_, err := d.Exec(ctx, `INSERT INTO connector_secrets (connector, sealed, updated_at) VALUES ($1, $2, persona_now())
		ON CONFLICT (connector) DO UPDATE SET sealed = $2, updated_at = persona_now()`, connector, sealed)
	return err
}

func (d *Store) DeleteConnectorSecret(ctx context.Context, connector string) error {
	_, err := d.Exec(ctx, `DELETE FROM connector_secrets WHERE connector = $1`, connector)
	return err
}
