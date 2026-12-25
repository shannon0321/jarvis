package settings

import (
	"context"
	"errors"
	"sync"
	"time"
)

const preferenceFresh = 5 * time.Second

// PreferenceStore reads and writes the complete saved profile. A provider without a store keeps an in-memory copy.
type PreferenceStore[P any] interface {
	Read(context.Context, *P) error
	Save(context.Context, P) error
}

type preferenceCache[P any] struct {
	change sync.Mutex
	mu     sync.Mutex
	value  *P
	at     time.Time
	gen    uint64
}

func (d *Domain[P]) InvalidatePreferences() {
	b := &d.preferences
	b.mu.Lock()
	b.at = time.Time{}
	b.mu.Unlock()
}

// SavedPreferences returns the saved profile and reports whether the read succeeded.
func (d *Domain[P]) SavedPreferences(ctx context.Context) (P, bool) {
	b := &d.preferences
	store := d.deps.Preferences()
	b.mu.Lock()
	if b.value != nil && (store == nil || d.deps.Now().Sub(b.at) < preferenceFresh) {
		v := *b.value
		b.mu.Unlock()
		return v, true
	}
	gen := b.gen
	b.mu.Unlock()

	var v P
	if store != nil {
		if err := store.Read(ctx, &v); err != nil {
			d.deps.Logf("assistant: settings: %v", err)
			var zero P
			return zero, false
		}
	}
	b.mu.Lock()
	if b.gen == gen {
		b.value, b.at = &v, d.deps.Now()
	} else if b.value != nil {
		v = *b.value
	}
	b.mu.Unlock()
	return v, true
}

// LastGoodPreferences preserves a known main conversation and its routing through a transient read failure.
func (d *Domain[P]) LastGoodPreferences(ctx context.Context) (P, bool) {
	if v, ok := d.SavedPreferences(ctx); ok {
		return v, true
	}
	b := &d.preferences
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.value != nil {
		return *b.value, true
	}
	var zero P
	return zero, false
}

func (d *Domain[P]) UpdatePreferences(ctx context.Context, change func(*P) error) (P, error) {
	b := &d.preferences
	b.change.Lock()
	defer b.change.Unlock()
	d.InvalidatePreferences()
	v, ok := d.SavedPreferences(ctx)
	var zero P
	if !ok {
		return zero, errors.New("the assistant's settings could not be read")
	}
	if err := change(&v); err != nil {
		return zero, err
	}
	if err := d.deps.ValidatePreference(v); err != nil {
		return zero, err
	}
	if store := d.deps.Preferences(); store != nil {
		if err := store.Save(ctx, v); err != nil {
			return zero, err
		}
	}
	b.mu.Lock()
	b.value, b.at = &v, d.deps.Now()
	b.gen++
	b.mu.Unlock()
	return v, nil
}
