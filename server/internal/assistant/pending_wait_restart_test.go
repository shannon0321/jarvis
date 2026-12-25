package assistant

import (
	"context"
	"sync"
)

// delayedWaitTestStore adds revision CAS only to the durable-wait fixtures. The shared memStore deliberately keeps
// its older, PutSetting-only capabilities because other APIs use those capabilities to reject unsupported writes.
type delayedWaitTestStore struct {
	Store
	mu sync.Mutex
}

func (st *delayedWaitTestStore) CompareSetting(ctx context.Context, key string, revision int64, value any) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var current delayedWaitDoc
	if _, err := st.Store.Setting(ctx, key, &current); err != nil {
		return false, err
	}
	if current.Revision != revision {
		return false, nil
	}
	if err := st.Store.PutSetting(ctx, key, value); err != nil {
		return false, err
	}
	return true, nil
}

func withDelayedWaitCAS(st Store) Store { return &delayedWaitTestStore{Store: st} }

// copyReceiptFixtureTasks mirrors the task/link snapshot that PostgreSQL reloads. planMemStore has no to-do tables;
// the new manager's receipt and turn-ledger memory deliberately stays separate.
func copyReceiptFixtureTasks(first, second *Service) {
	todoReadfirst := first.todos.Read()
	defer todoReadfirst.Close()
	todoEditsecond := second.todos.Edit()
	defer todoEditsecond.Close()
	replaceTestTodoItems(todoEditsecond, nil)
	for id, todo := range todoReadfirst.Entries() {
		copy := copyTodoLocked(todo)
		todoEditsecond.Put(id, &copy)
	}
	for ref := range todoEditsecond.ActiveOwners() {
		todoEditsecond.DeactivateAgent(ref)
	}
	for ref, id := range todoReadfirst.ActiveOwners() {
		todoEditsecond.ActivateAgent(ref, id)
	}
	for ref := range todoEditsecond.Workspaces() {
		todoEditsecond.UnbindWorkspace(ref)
	}
	for ref, id := range todoReadfirst.Workspaces() {
		todoEditsecond.BindWorkspace(ref, id)
	}
	todoEditsecond.SetLoaded(true)
}
