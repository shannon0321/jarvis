package askroute

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/pgjson"
)

type memory struct {
	mu   sync.Mutex
	vals map[string][]byte
}

func (m *memory) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m *memory) PutSetting(_ context.Context, key string, v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, err := pgjson.Marshal(v)
	if m.vals == nil {
		m.vals = map[string][]byte{}
	}
	m.vals[key] = raw
	return err
}

func attached(m *memory) *Book {
	var b Book
	b.Attach(func() Store { return m }, nil)
	return &b
}

func TestEscalatedCardsSurviveARestartAndAreTakenOnce(t *testing.T) {
	m := &memory{}
	now := time.Now()
	attached(m).Escalate("todo1", []string{"ix1", "ix2"}, now)
	b := attached(m)
	if c, ok := b.Take("ix1"); !ok || c.Todo != "todo1" {
		t.Fatalf("the escalation was forgotten: %+v %v", c, ok)
	}
	if _, ok := b.Take("ix1"); ok {
		t.Fatal("a card was taken twice")
	}
	if c, ok := attached(m).Take("ix2"); !ok || c.Todo != "todo1" {
		t.Fatalf("the card that stayed was forgotten: %+v %v", c, ok)
	}
	if _, ok := attached(m).Take("ix1"); ok {
		t.Fatal("a taken card came back after a restart")
	}
}

func TestOldCardsAreDroppedAtLoadAndTheBookIsBounded(t *testing.T) {
	m := &memory{}
	_ = m.PutSetting(context.Background(), StoreKey, state{Cards: map[string]Card{"old": {Todo: "t", At: time.Now().Add(-Keep - time.Hour)}}})
	b := attached(m)
	if _, ok := b.Take("old"); ok {
		t.Fatal("a card past its window was loaded")
	}
	now := time.Now()
	for i := range MaxKept + 10 {
		b.Escalate("t", []string{string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))}, now.Add(time.Duration(i)*time.Second))
	}
	if n := b.Len(); n > MaxKept {
		t.Fatalf("%d cards kept", n)
	}
}

type flaky struct {
	memory
	mu2     sync.Mutex
	failGet error
	puts    int
}

func (f *flaky) Setting(ctx context.Context, key string, out any) (bool, error) {
	f.mu2.Lock()
	err := f.failGet
	f.mu2.Unlock()
	if err != nil {
		return false, err
	}
	return f.memory.Setting(ctx, key, out)
}

func (f *flaky) PutSetting(ctx context.Context, key string, v any) error {
	f.mu2.Lock()
	f.puts++
	f.mu2.Unlock()
	return f.memory.PutSetting(ctx, key, v)
}

// A load that failed leaves the stored document alone: a save then would replace it with the new entries only.
func TestASaveAfterAFailedLoadDoesNotReplaceTheStoredDocument(t *testing.T) {
	f := &flaky{}
	now := time.Now()
	attached(&f.memory).Escalate("todo1", []string{"old"}, now)
	f.failGet = errors.New("store away")
	var b Book
	b.Attach(func() Store { return f }, nil)
	b.Escalate("todo2", []string{"new"}, now)
	if f.puts != 0 {
		t.Fatalf("%d writes: the second book saved after its load failed", f.puts)
	}
	f.mu2.Lock()
	f.failGet = nil
	f.mu2.Unlock()
	b.retry = time.Time{}
	if c, ok := b.Take("old"); !ok || c.Todo != "todo1" {
		t.Fatalf("the stored card was lost: %+v %v", c, ok)
	}
	if c, ok := b.Take("new"); !ok || c.Todo != "todo2" {
		t.Fatalf("the card made meanwhile was lost: %+v %v", c, ok)
	}
}

func TestACorruptDocumentIsTreatedAsAbsentAndOverwritten(t *testing.T) {
	m := &memory{vals: map[string][]byte{StoreKey: []byte("{not json")}}
	var logged int
	var b Book
	b.Attach(func() Store { return m }, func(string, ...any) { logged++ })
	b.Escalate("todo1", []string{"ix1"}, time.Now())
	if c, ok := attached(m).Take("ix1"); !ok || c.Todo != "todo1" || logged != 1 {
		t.Fatalf("the corrupt document was not replaced: %+v %v, logged %d", c, ok, logged)
	}
}
