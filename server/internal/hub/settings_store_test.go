package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// sharedStore is what a test hands both the hub and the assistant it runs in-process: the hub's store and the
// assistant's in one (as the database they share).
type sharedStore interface {
	Store
	assistant.Store
}

// settingsStore keeps settings in memory like the settings table.
type settingsStore struct {
	sharedStore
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

func (s *settingsStore) ListTodos(context.Context) ([]managerstore.TodoRow, error) { return nil, nil }
func (s *settingsStore) ListAllTodoSpaces(context.Context) ([]managerstore.TodoSpaceRow, error) {
	return nil, nil
}
func (s *settingsStore) ListAllTodoAgents(context.Context) ([]managerstore.TodoAgentRow, error) {
	return nil, nil
}

const (
	agentNamesSetting     = "agent.naming.v1"
	todoAcceptanceSetting = "assistant.acceptance"
	todoStagesSetting     = "assistant.todo_stages"
)

func (s *settingsStore) AgentName(ctx context.Context, machine, session string) (json.RawMessage, error) {
	return s.assistantRecord(ctx, agentNamesSetting, agentnaming.Key(machine, session))
}

func (s *settingsStore) AgentNames(ctx context.Context, machine string, sessions []string) (map[string]json.RawMessage, error) {
	records, err := s.assistantRecords(ctx, agentNamesSetting)
	names := make(map[string]json.RawMessage)
	for _, session := range sessions {
		if record := records[agentnaming.Key(machine, session)]; record != nil {
			names[session] = record
		}
	}
	return names, err
}

func (s *settingsStore) PutAgentName(_ context.Context, _, _, key string, record json.RawMessage) error {
	return s.putAssistantRecord(agentNamesSetting, key, record, nil)
}

func (s *settingsStore) TodoAcceptance(ctx context.Context, id string) (json.RawMessage, error) {
	return s.assistantRecord(ctx, todoAcceptanceSetting, id)
}

func (s *settingsStore) ActiveTodoAcceptance(ctx context.Context) (map[string]json.RawMessage, error) {
	return s.assistantRecords(ctx, todoAcceptanceSetting)
}

func (s *settingsStore) PutTodoAcceptance(_ context.Context, id string, record, outside json.RawMessage) error {
	return s.putAssistantRecord(todoAcceptanceSetting, id, record, outside)
}

func (s *settingsStore) TodoStage(ctx context.Context, id string) (json.RawMessage, error) {
	return s.assistantRecord(ctx, todoStagesSetting, id)
}

func (s *settingsStore) InventoryTodoStages(ctx context.Context) (map[string]json.RawMessage, error) {
	return s.assistantRecords(ctx, todoStagesSetting)
}

func (s *settingsStore) PutTodoStage(_ context.Context, id string, record json.RawMessage) error {
	return s.putAssistantRecord(todoStagesSetting, id, record, nil)
}

func (s *settingsStore) assistantRecord(ctx context.Context, key, id string) (json.RawMessage, error) {
	records, err := s.assistantRecords(ctx, key)
	return records[id], err
}

func (s *settingsStore) assistantRecords(ctx context.Context, key string) (map[string]json.RawMessage, error) {
	var records map[string]json.RawMessage
	_, err := s.Setting(ctx, key, &records)
	return records, err
}

func (s *settingsStore) putAssistantRecord(key, id string, record, outside json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	records := make(map[string]json.RawMessage)
	if data, ok := s.vals[key]; ok {
		if err := json.Unmarshal(data, &records); err != nil {
			return err
		}
	}
	if record == nil {
		delete(records, id)
	} else {
		records[id] = record
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if s.vals == nil {
		s.vals = make(map[string][]byte)
	}
	s.vals[key] = data
	s.puts++
	if outside != nil {
		s.vals["assistant.outside_decisions"] = bytes.Clone(outside)
		s.puts++
	}
	return nil
}
