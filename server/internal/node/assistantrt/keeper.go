package assistantrt

import (
	"sync"
	"time"
)

type residentProcess interface {
	comparable
	KeepOnReconnect() bool
}

type Parked[P residentProcess, Owner, Fallback comparable] struct {
	Processes      map[string]P
	RecoveryOwners map[string]Owner
	Fallbacks      map[string]Fallback
	Unavailable    map[string]time.Time
}

// Keeper transfers live processes, recovery ownership and model holds across a resident's connection loss.
type Keeper[P residentProcess, Owner, Fallback comparable] struct {
	mu     sync.Mutex
	parked Parked[P, Owner, Fallback]
}

func NewKeeper[P residentProcess, Owner, Fallback comparable]() *Keeper[P, Owner, Fallback] {
	k := &Keeper[P, Owner, Fallback]{}
	k.takeLocked()
	return k
}

// Keep parks eligible processes and returns those whose connection loss requires stopping them.
func (k *Keeper[P, Owner, Fallback]) Keep(owner Owner, processes map[string]P, recovering func(string) bool, fallbacks map[string]Fallback, unavailable map[string]time.Time) (stop []P) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for id, p := range processes {
		if !p.KeepOnReconnect() {
			stop = append(stop, p)
			delete(k.parked.RecoveryOwners, id)
			continue
		}
		k.parked.Processes[id] = p
		if recovering(id) {
			k.parked.RecoveryOwners[id] = owner
		} else {
			delete(k.parked.RecoveryOwners, id)
		}
	}
	if len(fallbacks) > 0 {
		if k.parked.Fallbacks == nil {
			k.parked.Fallbacks = make(map[string]Fallback, len(fallbacks))
		}
		for id, fallback := range fallbacks {
			k.parked.Fallbacks[id] = fallback
		}
	}
	if len(unavailable) > 0 {
		if k.parked.Unavailable == nil {
			k.parked.Unavailable = make(map[string]time.Time, len(unavailable))
		}
		for key, until := range unavailable {
			k.parked.Unavailable[key] = until
		}
	}
	return stop
}

// CarryRecovery records the owner of a failure observed during a reconnect, while the same process is parked.
func (k *Keeper[P, Owner, Fallback]) CarryRecovery(id string, process P, owner Owner) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.parked.Processes[id] != process {
		return false
	}
	k.parked.RecoveryOwners[id] = owner
	return true
}

func (k *Keeper[P, Owner, Fallback]) Forget(id string, process P) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.parked.Processes[id] == process {
		delete(k.parked.Processes, id)
	}
}

// Take releases the parked state for adoption. Each parked process is taken at most once.
func (k *Keeper[P, Owner, Fallback]) Take() Parked[P, Owner, Fallback] {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.takeLocked()
}

func (k *Keeper[P, Owner, Fallback]) takeLocked() Parked[P, Owner, Fallback] {
	parked := k.parked
	k.parked = Parked[P, Owner, Fallback]{Processes: map[string]P{}, RecoveryOwners: map[string]Owner{}}
	return parked
}

func (k *Keeper[P, Owner, Fallback]) TakeProcesses() map[string]P {
	k.mu.Lock()
	defer k.mu.Unlock()
	processes := k.parked.Processes
	k.parked.Processes = map[string]P{}
	return processes
}
