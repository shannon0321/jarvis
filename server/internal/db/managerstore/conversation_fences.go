package managerstore

import "sync"

type conversationFence struct {
	mu   sync.RWMutex
	refs int
}

type conversationFences struct {
	mu    sync.Mutex
	locks map[[2]string]*conversationFence
}

func (f *conversationFences) borrow(machine, session string) (*sync.RWMutex, func()) {
	key := [2]string{machine, session}
	f.mu.Lock()
	if f.locks == nil {
		f.locks = map[[2]string]*conversationFence{}
	}
	lock := f.locks[key]
	if lock == nil {
		lock = &conversationFence{}
		f.locks[key] = lock
	}
	lock.refs++
	f.mu.Unlock()
	return &lock.mu, func() {
		f.mu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(f.locks, key)
		}
		f.mu.Unlock()
	}
}

func (d *Store) withConversationWrite(machine, session string, fn func() error) error {
	fence, release := d.conversations.borrow(machine, session)
	defer release()
	if !fence.TryLock() {
		return ErrConversationSwitchBusy
	}
	defer fence.Unlock()
	return fn()
}
