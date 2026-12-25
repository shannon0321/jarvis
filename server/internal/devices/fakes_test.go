package devices

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

// settingsStore keeps settings in memory like the settings table.
type settingsStore struct {
	Store
	mu   sync.Mutex
	vals map[string][]byte
	puts int
}

func (s *settingsStore) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(b, out)
}

func (s *settingsStore) PutSetting(_ context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[key] = b
	s.puts++
	return nil
}

func (s *settingsStore) TakeSetting(ctx context.Context, key string, out any) (bool, error) {
	return s.Setting(ctx, key, out)
}

// recordingNode is a node answering the manager over pipes, recording the methods it was called with.
type recordingNode struct {
	mu    sync.Mutex
	calls []string
}

// machineDevices is a manager with settings in memory and one machine, m1.
func machineDevices(t *testing.T) (*Devices, *settingsStore, *Machine) {
	t.Helper()
	h := newTestDevices(t)
	st := &settingsStore{vals: map[string][]byte{}}
	h.opts.Store = st
	m := newMachine(h, MachineConfig{ID: "m1", Name: "box"})
	h.addEntry(m)
	return h, st, m
}
