package managerstore

import (
	"context"
	"encoding/json"
)

func (d *Store) LoadConditions(ctx context.Context) (json.RawMessage, error) {
	var state string
	if err := d.QueryRow(ctx, "SELECT coalesce((SELECT state FROM assistant_conditions WHERE singleton = 1), '{}')").Scan(&state); err != nil {
		return nil, err
	}
	return json.RawMessage(state), nil
}

func (d *Store) SaveConditions(ctx context.Context, state json.RawMessage) error {
	_, err := d.Exec(ctx, "INSERT INTO assistant_conditions (singleton, state) VALUES (1, ?) ON CONFLICT (singleton) DO UPDATE SET state = excluded.state", string(state))
	return err
}
