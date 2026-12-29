package assistant

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/viewmemo"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type fakeViewsStore struct {
	memStore
	lock  sync.Mutex
	views map[string]managerstore.AssistantViewRow
	feed  []managerstore.FeedRow
}

func (f *fakeViewsStore) CreateAssistantView(_ context.Context, v managerstore.AssistantViewRow, feed managerstore.FeedRow) error {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.views == nil {
		f.views = map[string]managerstore.AssistantViewRow{}
	}
	f.views[v.ID] = v
	f.feed = append(f.feed, feed)
	return nil
}
func (f *fakeViewsStore) AssistantView(_ context.Context, c, id string) (*managerstore.AssistantViewRow, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	v, ok := f.views[id]
	if !ok || v.Conversation != c {
		return nil, managerstore.ErrAssistantViewNotFound
	}
	return &v, nil
}
func (f *fakeViewsStore) AssistantViews(_ context.Context, c string) ([]managerstore.AssistantViewRow, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	out := []managerstore.AssistantViewRow{}
	for _, v := range f.views {
		if v.Conversation == c {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f *fakeViewsStore) UpdateAssistantView(_ context.Context, c, id string, expected int64, raw json.RawMessage, at time.Time) (*managerstore.AssistantViewRow, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	v, ok := f.views[id]
	if !ok || v.Conversation != c {
		return nil, managerstore.ErrAssistantViewNotFound
	}
	if v.Version != expected {
		return nil, managerstore.ErrAssistantViewVersion
	}
	v.View = raw
	v.Version++
	v.UpdatedAt = at
	f.views[id] = v
	return &v, nil
}
func (f *fakeViewsStore) Feed(_ context.Context, c string, since time.Time, limit int) ([]managerstore.FeedRow, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	var out []managerstore.FeedRow
	for _, v := range f.feed {
		if v.Conversation == c && v.At.After(since) && len(out) < limit {
			out = append(out, v)
		}
	}
	return out, nil
}

var _ viewmemo.Store = (*fakeViewsStore)(nil)
