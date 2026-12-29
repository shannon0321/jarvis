package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

const agentArchivesKey = "sessions.archived"
const agentNativeArchivesKey = "sessions.archived.native"

func (m *memStore) SessionArchive(ctx context.Context, machine, session string) (managerstore.SessionArchive, bool, error) {
	rows := map[string]managerstore.SessionArchive{}
	_, err := m.Setting(ctx, agentArchivesKey, &rows)
	row, ok := rows[runtimeListID(machine, session)]
	return row, ok, err
}

func (m *memStore) SessionArchives(ctx context.Context, machine string) ([]managerstore.SessionArchive, error) {
	rows := map[string]managerstore.SessionArchive{}
	_, err := m.Setting(ctx, agentArchivesKey, &rows)
	var result []managerstore.SessionArchive
	for _, row := range rows {
		if row.Session.MachineID == machine {
			result = append(result, row)
		}
	}
	return result, err
}

func (m *memStore) PutSessionArchives(ctx context.Context, entries []managerstore.SessionArchive, wish *managerstore.NativeSessionArchive) error {
	m.archivesMu.Lock()
	defer m.archivesMu.Unlock()
	rows := map[string]managerstore.SessionArchive{}
	if _, err := m.Setting(ctx, agentArchivesKey, &rows); err != nil {
		return err
	}
	for _, row := range entries {
		rows[runtimeListID(row.Session.MachineID, row.Session.SessionID)] = row
	}
	if wish == nil {
		return m.PutSetting(ctx, agentArchivesKey, rows)
	}
	native := map[string]managerstore.NativeSessionArchive{}
	if _, err := m.Setting(ctx, agentNativeArchivesKey, &native); err != nil {
		return err
	}
	key := runtimeListID(wish.MachineID, wish.SessionID)
	native[key] = *wish
	if err := m.PutSettings(ctx, map[string]any{agentArchivesKey: rows, agentNativeArchivesKey: native}); err != nil {
		return err
	}
	delete(m.archiveLegacy, key)
	return nil
}

func (m *memStore) NativeSessionArchive(ctx context.Context, machine, session string) (managerstore.NativeSessionArchive, bool, error) {
	rows, err := m.NativeSessionArchives(ctx, machine, []string{session})
	if len(rows) == 0 {
		return managerstore.NativeSessionArchive{}, false, err
	}
	return rows[0], true, err
}

func (m *memStore) NativeSessionArchives(ctx context.Context, machine string, sessions []string) ([]managerstore.NativeSessionArchive, error) {
	m.archivesMu.Lock()
	defer m.archivesMu.Unlock()
	rows := map[string]managerstore.NativeSessionArchive{}
	_, err := m.Setting(ctx, agentNativeArchivesKey, &rows)
	var out []managerstore.NativeSessionArchive
	for _, session := range sessions {
		key := runtimeListID(machine, session)
		if row, ok := rows[key]; ok {
			row.Legacy = m.archiveLegacy[key]
			out = append(out, row)
		}
	}
	return out, err
}

func (m *memStore) NativeSessionArchiveWork(ctx context.Context, machine string) ([]managerstore.NativeArchiveWork, error) {
	m.archivesMu.Lock()
	defer m.archivesMu.Unlock()
	rows := map[string]managerstore.NativeSessionArchive{}
	if _, err := m.Setting(ctx, agentNativeArchivesKey, &rows); err != nil {
		return nil, err
	}
	visible := map[string]managerstore.SessionArchive{}
	if _, err := m.Setting(ctx, agentArchivesKey, &visible); err != nil {
		return nil, err
	}
	var work []managerstore.NativeArchiveWork
	for key, row := range rows {
		if row.MachineID != machine {
			continue
		}
		desired := row.Archived
		if rec, ok := visible[key]; ok {
			desired = rec.Archived
		}
		if desired != row.Archived || row.State == nativeArchivePending || row.Blocked != nil {
			row.Legacy = m.archiveLegacy[key]
			work = append(work, managerstore.NativeArchiveWork{NativeSessionArchive: row, DesiredArchived: desired})
		}
	}
	return work, nil
}

func (m *memStore) PutNativeSessionArchive(ctx context.Context, row managerstore.NativeSessionArchive) error {
	m.archivesMu.Lock()
	defer m.archivesMu.Unlock()
	rows := map[string]managerstore.NativeSessionArchive{}
	if _, err := m.Setting(ctx, agentNativeArchivesKey, &rows); err != nil {
		return err
	}
	key := runtimeListID(row.MachineID, row.SessionID)
	rows[key] = row
	if err := m.PutSetting(ctx, agentNativeArchivesKey, rows); err != nil {
		return err
	}
	if m.archiveLegacy == nil {
		m.archiveLegacy = map[string]bool{}
	}
	m.archiveLegacy[key] = row.Legacy
	return nil
}
