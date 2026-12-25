package machineexec

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

// Results retains at most 64 Node responses, never commands, working directories or files.
type Results struct {
	mu    sync.Mutex
	views readview.Book
	items map[string]result
}

type result struct {
	name  string
	value proto.MachineExecResult
	until time.Time
}

func (r *Results) keep(ctx context.Context, c Caller, machine, name string, set Setting, v proto.MachineExecResult, w readview.Window, now time.Time) (string, error) {
	if len(v.Stdout)+len(v.Stderr) > 256<<10 {
		return "", errors.New("command ran; node output exceeded retention limit; do not rerun")
	}
	id := rand.Text()
	entry := result{name, v, now.Add(readview.Lifetime)}
	r.mu.Lock()
	if r.items == nil {
		r.items = map[string]result{}
	}
	oldest := ""
	for k, item := range r.items {
		if !now.Before(item.until) {
			delete(r.items, k)
			continue
		}
		if oldest == "" || item.until.Before(r.items[oldest].until) {
			oldest = k
		}
	}
	if len(r.items) >= 64 {
		delete(r.items, oldest)
	}
	r.items[id] = entry
	r.mu.Unlock()
	return r.project(ctx, c, machine, set, w, id, entry, now)
}

func (r *Results) read(ctx context.Context, c Caller, machine string, set Setting, w readview.Window, now time.Time) (string, error) {
	id := w.ID()
	r.mu.Lock()
	item, ok := r.items[id]
	r.mu.Unlock()
	if !ok || !now.Before(item.until) {
		return "", errors.New("output unavailable or expired; no command ran")
	}
	return r.project(ctx, c, machine, set, w, id, item, now)
}

func (r *Results) project(ctx context.Context, c Caller, machine string, set Setting, w readview.Window, id string, item result, now time.Time) (string, error) {
	scope := r.views.Bind(ctx, c.Machine+"\x00"+c.Session, Tool, c.Class, machine, set)
	v := item.value
	split := len(v.Stdout)
	page, err := w.Slice(v.Stdout+v.Stderr, id, scope, now)
	if err != nil {
		return "", err
	}
	n := min(len(page.Text), max(0, split-page.Offset))
	v.Stdout, v.Stderr = page.Text[:n], page.Text[n:]
	page.Text = ""
	raw, err := json.Marshal(struct {
		Machine string `json:"machine"`
		proto.MachineExecResult
		readview.Page
		StdoutBytes int `json:"retained_stdout_bytes"`
		StderrBytes int `json:"retained_stderr_bytes"`
	}{item.name, v, page, split, page.Total - split})
	return string(raw), err
}
