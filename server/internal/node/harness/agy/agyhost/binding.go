package agyhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Older nodes could assign a different host ID to an existing session.
func (m *Manager) sessionHost(session string) string {
	var id string
	if readJSON(filepath.Join(m.config.Root, "bindings", session+".json"), &id) == nil && hostID.MatchString(id) {
		return id
	}
	return session
}

// OwnsSession recognizes the on-disk launch record of a managed host.
func (m *Manager) OwnsSession(session string) bool {
	if !hostID.MatchString(session) {
		return false
	}
	info, err := os.Stat(filepath.Join(m.config.Root, m.sessionHost(session), "launch.json"))
	return err == nil && info.Mode().IsRegular()
}

var errUnbound = errors.New("Antigravity host is waiting for a session binding")

// RefreshBinding replaces the ticket a host's gateway reads on each call,
// without starting a server.
func (m *Manager) RefreshBinding(_ context.Context, session, ticket string) error {
	if !hostID.MatchString(session) || ticket == "" {
		return errUnbound
	}
	defer m.lockHost("session:" + session)()
	id := m.sessionHost(session)
	defer m.lockHost(id)()
	dir := filepath.Join(m.config.Root, id)
	if _, err := os.Stat(filepath.Join(dir, "launch.json")); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "binding.json")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fs.ErrNotExist
		}
		return err
	}
	return replaceBinding(dir, Binding{SessionID: session, Ticket: ticket})
}
