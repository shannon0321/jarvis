package agentrows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	maxQueryBytes = 512
	maxTerms      = 16
	maxHistories  = 24
	historyItems  = 24
	historyBytes  = 256 << 10
	historyWait   = time.Second
	historyReads  = 4
)

type Group int

const (
	Active Group = iota
	Free
)

type Row struct {
	Machine assistantwire.Device
	Session proto.Session
	Group   Group
	// TodoID and TodoTitle are the to-do the Agent works on, else the latest it worked on; "" for none.
	TodoID, TodoTitle string
	RecentAt          time.Time
}

type readHistory func(context.Context, string, string, any, any) error

type Search struct {
	terms []string
	read  readHistory
}

func NewSearch(query string, read readHistory) Search {
	if len(query) > maxQueryBytes {
		return Search{read: read}
	}
	return Search{strings.Fields(strings.ToLower(query)), read}
}

// Filter matches every word across the visible row and its recent conversation.
// The caller supplies in-scope rows in list order. History reads never change
// that order and never return transcript text to the model.
func (s Search) Filter(ctx context.Context, rows []Row) (matches []Row, partial bool) {
	if len(s.terms) == 0 || len(s.terms) > maxTerms {
		return nil, true
	}
	type probe struct {
		index   int
		missing uint16
	}
	hits := make([]bool, len(rows))
	probes := make(chan probe, maxHistories)
	for i, row := range rows {
		missing := s.metadata(row)
		switch {
		case missing == 0:
			hits[i] = true
		case !row.Machine.Online || len(probes) == cap(probes):
			partial = true
		default:
			probes <- probe{i, missing}
		}
	}
	close(probes)
	ctx, cancel := context.WithTimeout(ctx, historyWait)
	defer cancel()
	var wg sync.WaitGroup
	unread := make(chan struct{}, len(probes))
	for range min(historyReads, len(probes)) {
		wg.Go(func() {
			for p := range probes {
				row := rows[p.index]
				var page searchPage
				if ctx.Err() != nil || s.read(ctx, row.Machine.ID, assistantwire.DeviceSessionItems,
					map[string]any{"session_id": row.Session.SessionID, "limit": historyItems, "lazy_images": true}, &page) != nil {
					unread <- struct{}{}
					continue
				}
				hits[p.index] = s.inHistory(page, p.missing)
				if page.Partial {
					unread <- struct{}{}
				}
			}
		})
	}
	wg.Wait()
	for i, row := range rows {
		if hits[i] {
			matches = append(matches, row)
		}
	}
	return matches, partial || len(unread) != 0
}

func (s Search) metadata(row Row) uint16 {
	missing := uint16(1<<len(s.terms) - 1)
	c := row.Session
	for _, field := range []string{row.TodoID, row.TodoTitle, c.Title, c.Cwd, c.WorkspaceCwd, c.RepoRoot, c.SpaceName, c.SlotName, c.LastText} {
		missing = s.match(field, missing)
	}
	if c.Work != nil && c.Work.Phase != proto.WorkWorking {
		missing = s.match(c.Work.Line, missing)
	}
	return missing
}

func (s Search) match(text string, missing uint16) uint16 {
	if text == "" || missing == 0 {
		return missing
	}
	text = strings.ToLower(text)
	for i, term := range s.terms {
		bit := uint16(1 << i)
		if missing&bit != 0 && strings.Contains(text, term) {
			missing &^= bit
		}
	}
	return missing
}

type searchPage struct {
	Items []struct {
		Kind string `json:"kind"`
		Role string `json:"role"`
		Text string `json:"text"`
	} `json:"items"`
	Partial bool `json:"partial"`
}

func (p *searchPage) UnmarshalJSON(data []byte) error {
	if len(data) > historyBytes {
		return errors.New("agent search history page exceeds its byte limit")
	}
	type page searchPage
	return json.Unmarshal(data, (*page)(p))
}

func (s Search) inHistory(page searchPage, missing uint16) bool {
	for _, item := range page.Items[max(0, len(page.Items)-historyItems):] {
		if item.Kind == proto.KindText && (item.Role == "user" || item.Role == "assistant") {
			missing = s.match(item.Text, missing)
		}
	}
	return missing == 0
}
