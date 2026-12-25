package sessions

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const OfflineWindow = 7 * 24 * time.Hour
const MaxAssistantOffline = 100

// ClaudeOfflineFiles is the discovery snapshot used for one recent-transcripts scan.
type ClaudeOfflineFiles struct {
	Paths                  []string
	Kept, Forked, Unlisted map[string]bool
}

// ClaudeOfflineReader reads native Claude metadata and exposes the node's filtering policies.
type ClaudeOfflineReader interface {
	AssistantProject(string) bool
	FilteredClaude(string) bool
	ClaudeOneShot(id, project, path string, info os.FileInfo) bool
	RestingClaudeRow(id, path string, info os.FileInfo, assistant, kept bool) (proto.Session, bool)
}

// ScanOfflineClaude selects recent transcripts in native file order, with a separate quota for assistant sessions. A
// rejected candidate or older duplicate never spends a slot.
func (d *Domain) ScanOfflineClaude(source ClaudeOfflineFiles, reader ClaudeOfflineReader) []proto.Session {
	var out []proto.Session
	// Which count a transcript is listed under: the assistant's conversations are counted on their own (a script running
	// `claude -p` hundreds of times a day filled the 80 newest with its sessions, and the "Chat" tab lost every conversation
	// quieter than a couple of hours, #2105); kept ones are not counted.
	const (
		others = iota
		assistants
		keptOnes
	)
	type cand struct {
		path  string
		st    os.FileInfo
		count int
	}
	var cands []cand
	for _, p := range source.Paths {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if !nodeclient.ValidSessionID(id) {
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if source.Kept[id] { // the main conversation: listed however long it has been quiet and however busy the machine
			cands = append(cands, cand{p, st, keptOnes})
			continue
		}
		if d.now().Sub(st.ModTime()) > OfflineWindow {
			continue
		}
		if st.Size() < 2048 && !source.Forked[id] {
			continue
		}
		if reader.AssistantProject(filepath.Base(filepath.Dir(p))) {
			cands = append(cands, cand{p, st, assistants})
			continue
		}
		// Another platform's runs (agentfilters.go) go before the newest are counted: hundreds a day would crowd out
		// the user's own. So do a program's one-shot runs (`claude -p`, claude_oneshot.go).
		if !source.Forked[id] && reader.FilteredClaude(p) {
			continue
		}
		if !source.Forked[id] && !source.Unlisted[id] && reader.ClaudeOneShot(id, filepath.Base(filepath.Dir(p)), p, st) {
			continue
		}
		cands = append(cands, cand{p, st, others})
	}
	// Newest first, and only what is listed counts: a session the filters below leave out (a blocked or out-of-scope
	// directory, a probe that never said anything, an older copy) took one of the 80 and pushed a listed one out.
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].st.ModTime().After(cands[j].st.ModTime()) })
	limit := [...]int{others: 80, assistants: MaxAssistantOffline, keptOnes: len(cands)}
	var counted [3]int
	listed := map[string]bool{}
	for _, c := range cands {
		id := strings.TrimSuffix(filepath.Base(c.path), ".jsonl")
		if listed[id] {
			continue // an older copy in another config directory (newest first): it used to win, and list the session twice
		}
		listed[id] = true
		if counted[c.count] >= limit[c.count] {
			continue
		}
		s, ok := reader.RestingClaudeRow(id, c.path, c.st, c.count == assistants, source.Kept[id] || source.Forked[id])
		if !ok {
			continue
		}
		out = append(out, s)
		counted[c.count]++
	}
	return out
}
