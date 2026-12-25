// Package residentlock coordinates service changes with the resident listener.
package residentlock

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/link"
)

func RetirementRequested(socket string) (bool, error) { return held(socket + ".retire") }

func Held(socket string) (bool, error) { return held(socket + ".run") }

func held(path string) (bool, error) {
	lock, err := link.LockFileHandle(path, false)
	if errors.Is(err, link.ErrLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lock.Close()
}

// Retire keeps other residents from taking the listener while a service
// definition changes. A legacy or busy owner keeps its lease and keeps serving.
func Retire(ctx context.Context, socket string, change func() error) error {
	claim, err := link.LockFileHandle(socket+".retire", false)
	if err != nil {
		return err
	}
	defer claim.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		owner, err := link.LockFileHandle(socket+".run", false)
		if err == nil {
			defer owner.Close()
			return change()
		}
		if !errors.Is(err, link.ErrLocked) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("resident service change deferred: runtime has not released its listener")
		case <-ticker.C:
		}
	}
}
