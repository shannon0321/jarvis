package transcript

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// LoopDetector tracks parsed tool items. It retains only hashes and bounded
// metadata, never tool arguments or results. The caller owns one detector per file.
type LoopDetector struct {
	pending   []loopCall
	history   []loopCall
	candidate *proto.ToolLoop
	period    int
}

type loopCall struct {
	tool                   string
	id, input, result      [32]byte
	at, resultAt           time.Time
	ready, polling, failed bool
}

// Clone makes an independent copy for an incremental file read.
func (d LoopDetector) Clone() LoopDetector {
	d.pending = append([]loopCall(nil), d.pending...)
	d.history = append([]loopCall(nil), d.history...)
	if d.candidate != nil {
		c := *d.candidate
		d.candidate = &c
	}
	return d
}

// Candidate returns the current repetition summary.
func (d *LoopDetector) Candidate() *proto.ToolLoop {
	if d.candidate == nil {
		return nil
	}
	c := *d.candidate
	return &c
}

func (d *LoopDetector) reset() { *d = LoopDetector{} }

func loopHash(raw json.RawMessage) [32]byte {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) == nil {
		if normalized, err := json.Marshal(value); err == nil {
			return sha256.Sum256(normalized)
		}
	}
	return sha256.Sum256(raw)
}

// Line feeds a complete line when the node has no current parsed transcript.
func (d *LoopDetector) Line(line []byte) {
	ParseLine(0, line, &Meta{toolLoop: d})
}

// observeToolLoop consumes the canonical item identity with the complete source
// payload, before clipping and without adding hashes to the item or the wire.
func (m *Meta) observeToolLoop(it *proto.Item, raw json.RawMessage) {
	if d := m.toolLoop; d != nil {
		switch it.Kind {
		case proto.KindToolUse:
			d.call(it.ToolUseID, it.ToolName, raw, it.TS)
		case proto.KindToolResult:
			d.result(it.ToolUseID, raw, it.IsError, it.TS)
		}
	}
}

func (m *Meta) resetToolLoop() {
	if m.toolLoop != nil {
		m.toolLoop.reset()
	}
}

// A tool-result-only Claude user record is not a prompt. Even a prompt that
// projects no visible item (or carries a tool result itself) breaks the loop.
func (m *Meta) toolLoopUserBlocks(blocks []block) {
	if m.toolLoop == nil {
		return
	}
	hasResult := false
	for _, b := range blocks {
		switch b.Type {
		case "text", "image":
			m.resetToolLoop()
			return
		case "tool_result":
			hasResult = true
		}
	}
	if !hasResult {
		m.resetToolLoop()
	}
}

func (f *File) enableToolLoop(m *Meta) {
	if f.sources.ToolLoop && !m.Sidechain && m.toolLoop == nil {
		m.toolLoop = &LoopDetector{}
	}
}

// ToolLoopAt reuses normal ingestion only when it covers the observed file
// revision. A missing snapshot or a busy reader leaves the bounded scan to the
// caller; a session list never waits on a page read.
func (f *File) ToolLoopAt(path string, st os.FileInfo) (LoopDetector, int64, bool) {
	if !f.mu.TryLock() {
		return LoopDetector{}, 0, false
	}
	defer f.mu.Unlock()
	if f.meta.toolLoop == nil || f.Path != path || f.indexed != nil || compressedTranscript(path) ||
		f.offset != st.Size() || !f.readMtime.Equal(st.ModTime()) || inode(st) != 0 && f.ino != inode(st) {
		return LoopDetector{}, 0, false
	}
	return f.meta.toolLoop.Clone(), f.offset - int64(len(f.partial)), true
}

func safeToolName(name string) bool {
	if len(name) == 0 || len(name) > 80 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func (d *LoopDetector) call(id, name string, input json.RawMessage, at time.Time) {
	if id == "" || !safeToolName(name) || at.IsZero() {
		d.reset()
		return
	}
	if len(d.pending) >= 128 {
		d.reset()
	}
	tool := turnmodel.NameOf(name)
	c := loopCall{id: sha256.Sum256([]byte(id)), tool: tool, input: loopHash(input), at: at, polling: turnmodel.IsPollingTool(name, input)}
	if d.candidate != nil {
		expected := d.history[len(d.history)-d.period+len(d.pending)%d.period]
		last := d.history[len(d.history)-1]
		if c.polling || at.Sub(last.at) < 0 || at.Sub(last.at) >= 30*time.Second || c.tool != expected.tool || c.input != expected.input {
			d.candidate = nil
			d.period = 0
		}
	}
	d.pending = append(d.pending, c)
}

func (d *LoopDetector) result(id string, output json.RawMessage, failed bool, at time.Time) {
	if at.IsZero() {
		// Without a result time there is no way to exclude slow polling.
		d.reset()
		return
	}
	key := sha256.Sum256([]byte(id))
	for i := range d.pending {
		if d.pending[i].id == key {
			d.pending[i].result = loopHash(output)
			d.pending[i].resultAt = at
			d.pending[i].ready, d.pending[i].failed = true, failed
			break
		}
	}
	for len(d.pending) > 0 && d.pending[0].ready {
		c := d.pending[0]
		d.pending = d.pending[1:]
		d.add(c)
	}
}

func sameLoopCall(a, b loopCall) bool {
	return a.tool == b.tool && a.input == b.input && a.result == b.result && a.failed == b.failed
}

func (d *LoopDetector) add(c loopCall) {
	if c.polling {
		d.history = nil
		d.candidate = nil
		d.period = 0
		return
	}
	if len(d.history) > 0 {
		last := d.history[len(d.history)-1]
		resultGap := c.resultAt.Sub(last.resultAt)
		// Concurrent calls may complete out of order; the absolute gap handles either order.
		if delta := c.at.Sub(last.at); delta < 0 || delta >= 30*time.Second || resultGap >= 30*time.Second || resultGap <= -30*time.Second {
			d.history = nil
			d.candidate = nil
			d.period = 0
		}
	}
	d.history = append(d.history, c)
	if len(d.history) > 90 {
		copy(d.history, d.history[len(d.history)-90:])
		d.history = d.history[:90]
	}
	for period := 1; period <= 3; period++ {
		minCount := period * 3
		if period == 1 {
			minCount = 4
		}
		count := 0
		for i := len(d.history) - 1; i >= 0; i-- {
			if !sameLoopCall(d.history[i], d.history[len(d.history)-1-(len(d.history)-1-i)%period]) {
				break
			}
			count++
		}
		if count < minCount {
			continue
		}
		first := d.history[len(d.history)-count]
		start, tool := first.at, first.tool
		if d.candidate != nil && d.period == period && d.candidate.Since.Before(start) {
			start, tool = d.candidate.Since, d.candidate.Tool
			count = d.candidate.Count + 1
		}
		d.candidate = &proto.ToolLoop{Tool: tool, Count: count, Since: start}
		d.period = period
		return
	}
	d.candidate = nil
	d.period = 0
}
