package runtime

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func ForwardText(bases *map[string]string, notify func(string, any) error, stream bool, p proto.SessionTextDelta, raw json.RawMessage) {
	if !stream || p.Phase != "" && p.Phase != "answer" {
		_ = notify("session.delta", raw)
		return
	}
	for patch := range proto.TextPatches((*bases)[p.SessionID], p.Text) {
		if err := notify("session.text_patch", proto.SessionTextPatch{
			SessionID: p.SessionID, TextPatch: patch, LiveAnchor: p.LiveAnchor,
		}); err != nil {
			delete((*bases), p.SessionID)
			return
		}
	}
	if p.Text == "" {
		delete((*bases), p.SessionID)
		return
	}
	if (*bases) == nil {
		(*bases) = make(map[string]string)
	}
	(*bases)[p.SessionID] = p.Text
}

// TextWindows combines cumulative answer snapshots. The caller owns the
// same output lock as ForwardText. The first token leads each burst and a
// fixed deadline delivers its latest revision even during continuous output.
type TextWindows map[string]*textWindow

type textWindow struct {
	anchor  proto.LiveAnchor
	timer   *time.Timer
	pending func()
}

func (windows *TextWindows) Push(lock sync.Locker, p proto.SessionTextDelta, emit func()) {
	id := p.SessionID
	anchor := p.LiveAnchor
	anchor.Rev = 0
	body := p.Text != "" && (p.Phase == "" || p.Phase == "answer")
	if w := (*windows)[id]; w != nil {
		if body && anchor == w.anchor {
			w.pending = emit
			return
		}
		windows.Flush(id)
	}
	emit()
	if !body {
		return
	}
	if *windows == nil {
		*windows = make(TextWindows)
	}
	w := &textWindow{anchor: anchor}
	(*windows)[id] = w
	w.timer = time.AfterFunc(75*time.Millisecond, func() {
		lock.Lock()
		defer lock.Unlock()
		if (*windows)[id] == w {
			windows.Flush(id)
		}
	})
}

func (windows TextWindows) Flush(id string) {
	if w := windows[id]; w != nil {
		delete(windows, id)
		w.timer.Stop()
		if w.pending != nil {
			w.pending()
		}
	}
}
