package legacyimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type archiveInventory struct {
	tables    map[string]bool
	sequences map[string]bool
}

func findArchive(ctx context.Context, hub, manager pgx.Tx) (archiveInventory, error) {
	hubTables, err := postgresTables(ctx, hub)
	if err != nil || !slices.Contains(hubTables, "manager_moved") {
		return archiveInventory{}, err
	}
	var hubPeer, managerPeer string
	if err := hub.QueryRow(ctx, `SELECT peer FROM public.manager_moved WHERE direction='out'`).Scan(&hubPeer); err != nil {
		return archiveInventory{}, fmt.Errorf("confirm Hub move-out record: %w", err)
	}
	if err := manager.QueryRow(ctx, `SELECT peer FROM public.manager_moved WHERE direction='in'`).Scan(&managerPeer); err != nil {
		return archiveInventory{}, fmt.Errorf("confirm Manager move-in record: %w", err)
	}
	hubID, err := postgresIdentity(ctx, hub)
	if err != nil {
		return archiveInventory{}, err
	}
	managerID, err := postgresIdentity(ctx, manager)
	if err != nil {
		return archiveInventory{}, err
	}
	if hubPeer != managerID || managerPeer != hubID {
		return archiveInventory{}, errors.New("the legacy move records do not identify this Hub and Manager pair")
	}
	managerTables, err := postgresTables(ctx, manager)
	if err != nil {
		return archiveInventory{}, err
	}
	tables := make(map[string]bool, len(managerTables))
	for _, name := range managerTables {
		tables[name] = true
	}
	managerSequences, err := postgresSequenceNames(ctx, manager)
	if err != nil {
		return archiveInventory{}, err
	}
	sequences := make(map[string]bool, len(managerSequences))
	for _, name := range managerSequences {
		sequences[name] = true
	}
	return archiveInventory{tables: tables, sequences: sequences}, nil
}

func postgresIdentity(ctx context.Context, tx pgx.Tx) (string, error) {
	var id int64
	var database string
	err := tx.QueryRow(ctx, `SELECT system_identifier,current_database() FROM pg_control_system()`).Scan(&id, &database)
	if err != nil {
		return "", fmt.Errorf("read PostgreSQL database identity: %w", err)
	}
	return fmt.Sprintf("%d/%s", id, database), nil
}

func createArchiveTable(ctx context.Context, dst *sql.Tx, plan tablePlan) error {
	columns := make([]string, len(plan.columns))
	for i, c := range plan.columns {
		kind := sqliteType(c.pgType)
		if kind == "" {
			return fmt.Errorf("unsupported legacy archive column %s with type %s", c.name, c.pgType)
		}
		columns[i] = quote(c.name) + " " + kind
	}
	_, err := dst.ExecContext(ctx, `CREATE TABLE `+quote(plan.target)+" ("+strings.Join(columns, ",")+") STRICT")
	return err
}
