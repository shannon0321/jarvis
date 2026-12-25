package settings

import (
	"context"
	"errors"
	"testing"
	"time"
)

type preferenceFixture struct {
	value            string
	readErr, saveErr error
	reads            int
}

func (f *preferenceFixture) Read(_ context.Context, out *string) error {
	f.reads++
	*out = f.value
	return f.readErr
}

func (f *preferenceFixture) Save(_ context.Context, value string) error {
	if f.saveErr == nil {
		f.value = value
	}
	return f.saveErr
}

func TestPreferenceCacheRefreshAndKeepsLastGoodOnFailedRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Unix(1000, 0)
	st := &preferenceFixture{value: "initial"}
	d := New(Dependencies[string]{
		Now:                func() time.Time { return now },
		Preferences:        func() PreferenceStore[string] { return st },
		Logf:               t.Logf,
		ValidatePreference: func(string) error { return nil },
	})
	if got, ok := d.SavedPreferences(ctx); !ok || got != "initial" {
		t.Fatalf("initial read = %q, %v", got, ok)
	}
	st.value = "changed"
	if got, ok := d.SavedPreferences(ctx); !ok || got != "initial" || st.reads != 1 {
		t.Fatalf("cached read = %q, %v, reads %d", got, ok, st.reads)
	}
	now = now.Add(preferenceFresh)
	if got, ok := d.SavedPreferences(ctx); !ok || got != "changed" || st.reads != 2 {
		t.Fatalf("expired read = %q, %v, reads %d", got, ok, st.reads)
	}
	st.value, st.readErr = "partial", errors.New("read failed")
	d.InvalidatePreferences()
	if got, ok := d.SavedPreferences(ctx); ok || got != "" {
		t.Fatalf("failed read = %q, %v", got, ok)
	}
	if got, ok := d.LastGoodPreferences(ctx); !ok || got != "changed" {
		t.Fatalf("last good = %q, %v", got, ok)
	}
}

func TestPreferenceFailedWriteLeavesStoredAndCachedValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := &preferenceFixture{value: "prior", saveErr: errors.New("write failed")}
	d := New(Dependencies[string]{
		Now:                func() time.Time { return time.Unix(1000, 0) },
		Preferences:        func() PreferenceStore[string] { return st },
		Logf:               t.Logf,
		ValidatePreference: func(string) error { return nil },
	})
	patch := func(v *string) error { *v = "next"; return nil }
	if _, err := d.UpdatePreferences(ctx, patch); !errors.Is(err, st.saveErr) {
		t.Fatalf("write error = %v", err)
	}
	if got, ok := d.SavedPreferences(ctx); !ok || got != "prior" || st.value != "prior" {
		t.Fatalf("after failed write = %q, %v, stored %q", got, ok, st.value)
	}
	st.saveErr = nil
	if got, err := d.UpdatePreferences(ctx, patch); err != nil || got != "next" || st.value != "next" {
		t.Fatalf("after retry = %q, %v, stored %q", got, err, st.value)
	}
}
