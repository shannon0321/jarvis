package agyruntime

import (
	"bufio"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	diskDiscoverWindow = 30 * 24 * time.Hour
	diskDiscoverMax    = 120
)

type KnownSession struct {
	Session      proto.Session
	Conversation string
	Main         bool
	// Window is the main conversation's window the node last sent
	// (assistant.main_compact_window); 0 when it knows none.
	Window uint32
}

func isUUID(raw string) bool {
	if len(raw) != 36 || raw[8] != '-' || raw[13] != '-' || raw[18] != '-' || raw[23] != '-' || strings.ToLower(raw) != raw {
		return false
	}
	decoded, err := hex.DecodeString(strings.ReplaceAll(raw, "-", ""))
	return err == nil && len(decoded) == 16
}

func readMetadata(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 16<<20))
}

func (r *Runtime) resolveDiskCwd(data string, meta diskMetadata) string {
	if meta.Summary == nil {
		return ""
	}
	home := r.cfg.Home
	directory := r.cfg.WorkspaceDirectory
	if directory == nil {
		homeDir, _ := os.Stat(home)
		directory = func(path string) string {
			if st, err := os.Stat(path); err == nil && st.IsDir() && (homeDir == nil || !os.SameFile(st, homeDir)) {
				return path
			}
			return ""
		}
	}
	for _, raw := range meta.Summary.WorkspaceURIs {
		path := raw
		if uri, err := url.Parse(raw); err == nil && uri.Scheme == "file" && uri.Host == "" {
			path = uri.Path
			if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
				path = path[1:]
			}
		}
		if !filepath.IsAbs(path) {
			continue
		}
		path = filepath.Clean(path)
		base := filepath.Base(path)
		if path == data || strings.HasPrefix(path, data+string(filepath.Separator)) ||
			strings.HasPrefix(base, "persona-check-") || strings.HasPrefix(base, "agy-probe-") {
			continue
		}
		if path != home && directory(path) != "" {
			return path
		}
	}
	return ""
}

func parseDiskTime(raw string) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, raw)
	return at.UTC()
}

func nativeArchived(meta diskMetadata) bool {
	return meta.Archived || meta.Summary != nil && meta.Summary.Archived
}

func nativeDeleted(meta diskMetadata) bool {
	return meta.Deleted || meta.Summary != nil && meta.Summary.Deleted
}

func excludedConversation(meta diskMetadata) bool {
	return nativeDeleted(meta) || meta.IsInternal ||
		meta.Summary != nil && (meta.Summary.ParentConversationID != "" || meta.Summary.AgentName == "persona-model-run")
}

// ConversationRoot is the store that has the conversation: the one with its transcript, or Persona's of two alike. A
// terminal's keeps its original one on explicit resume. New sessions and their forks live in Persona's store, whatever
// has their name in the terminal's: an Agent that is told to leave a file in a conversation's folder makes that folder
// there, since only the conversation's own server sees Persona's at that path.
func ConversationRoot(data, managed, id string) string {
	if managed == "" {
		return data
	}
	if ours := kept(managed, id); isUUID(id) && ours != keptTranscript && kept(data, id) > ours {
		return data
	}
	return managed
}

const (
	keptNothing    = iota
	keptDatabase   // of a conversation without a first line, or from before the exports
	keptTranscript // the export of it, which conversations from before the databases have alone
)

// kept is how much of a conversation a store has. A folder of its name is nothing.
func kept(root, id string) int {
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		if info, err := os.Stat(transcriptPath(root, id, name)); err == nil && info.Mode().IsRegular() {
			return keptTranscript
		}
	}
	if hasNativeStore(root, id) {
		return keptDatabase
	}
	return keptNothing
}

// BrainPath maps path, at or under one conversation's brain folder as an Antigravity session names it
// (<home>/.gemini/antigravity-cli/brain/<conversation id>/…, home the node's), to that folder in the store the node
// keeps the conversation in (ConversationRoot of data and managed). A session Persona hosts runs on an isolated profile
// whose brain links into the managed store, so the path it names does not exist under home itself. root is the
// conversation's brain folder in that store, which mapped stays in. ok is false for any other path, a folder that is
// no conversation's, a conversation whose store is the very folder the path names, and a file that is only there.
func BrainPath(path, home, data, managed string) (mapped, root string, ok bool) {
	if home == "" || !filepath.IsAbs(path) {
		return "", "", false
	}
	rel, err := filepath.Rel(filepath.Join(home, ".gemini", "antigravity-cli", "brain"), filepath.Clean(path))
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", false
	}
	id, rest, _ := strings.Cut(filepath.ToSlash(rel), "/")
	if !isUUID(id) {
		return "", "", false
	}
	root = filepath.Join(ConversationRoot(data, managed, id), "brain", id)
	mapped = filepath.Join(root, filepath.FromSlash(rest))
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	if mapped == filepath.Clean(path) || !exists(mapped) && exists(path) {
		return "", "", false
	}
	return mapped, root, true
}

func (r *Runtime) dataFor(id string) string {
	return ConversationRoot(r.cfg.Data, r.cfg.ManagedData, id)
}

func hasNativeStore(data, uuid string) bool {
	for _, suffix := range []string{".db", ".pb"} {
		if info, err := os.Stat(filepath.Join(data, "conversations", uuid+suffix)); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return true
		}
	}
	return false
}

// firstInput reads the compact export first. A native store can predate the
// exports, but a present export must identify a top-level user conversation.
func firstInput(data, uuid string) (user, exported bool, at time.Time) {
	logs := filepath.Join(data, "brain", uuid, ".system_generated", "logs")
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		f, err := os.Open(filepath.Join(logs, name))
		if err != nil {
			continue
		}
		scan := bufio.NewScanner(f)
		scan.Buffer(nil, 256<<10)
		ok := scan.Scan()
		_ = f.Close()
		if !ok && scan.Err() == nil {
			continue
		}
		var step struct {
			Type      string
			Source    string
			CreatedAt string `json:"created_at"`
		}
		if !ok || json.Unmarshal(scan.Bytes(), &step) != nil {
			return false, true, time.Time{}
		}
		user = step.Type == "USER_INPUT" && (step.Source == "USER_EXPLICIT" || step.Source == "")
		return user, true, parseDiskTime(step.CreatedAt)
	}
	return false, false, time.Time{}
}

func (r *Runtime) discoverDisk(data string, catalog map[string]diskMetadata) []row {
	rows := make([]row, 0, len(catalog))
	for uuid, meta := range catalog {
		if s, ok := r.diskRow(data, uuid, meta); ok {
			rows = append(rows, s)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].UpdatedAt.Equal(rows[j].UpdatedAt) {
			return rows[i].UpdatedAt.After(rows[j].UpdatedAt)
		}
		return rows[i].SessionID < rows[j].SessionID
	})
	return rows
}

func (r *Runtime) diskRow(data, uuid string, meta diskMetadata) (row, bool) {
	if !isUUID(uuid) || meta.Summary == nil || meta.Summary.Steps <= 0 || excludedConversation(meta) {
		return row{}, false
	}
	cwd := r.resolveDiskCwd(data, meta)
	if cwd == "" {
		return row{}, false
	}
	user, exported, firstAt := firstInput(data, uuid)
	if exported && !user || !exported && !hasNativeStore(data, uuid) {
		return row{}, false
	}
	updatedAt := parseDiskTime(cmp.Or(meta.LastInput, meta.Summary.UpdatedAt, meta.LastModified))
	if updatedAt.IsZero() {
		updatedAt = firstAt
	}
	if updatedAt.IsZero() {
		return row{}, false
	}
	return row{
		sessionRow: sessionRow{
			SessionID: "agy-" + uuid, Agent: "agy", Launcher: "agy", Cwd: cwd,
			Title: strings.TrimSpace(meta.Summary.Title), TitleSource: proto.TitleSourceRuntime,
			Status: proto.StatusIdle, UpdatedAt: updatedAt, Archived: nativeArchived(meta),
		},
		nativeRow: nativeRow{Conversation: uuid, discovered: true},
	}, true
}

func (r *Runtime) attachKnownLocked(known KnownSession, catalog map[string]diskMetadata) {
	s := known.Session
	cascade := known.Conversation
	if cascade == "" {
		cascade, _ = nativeID(s.SessionID)
	}
	if !isUUID(cascade) || excludedConversation(catalog[cascade]) {
		return
	}
	if existing, ok := r.sessions[s.SessionID]; ok {
		existing.StartedByPersona = true
		if filepath.IsAbs(s.Cwd) {
			existing.Cwd = s.Cwd
		}
		r.sessions[s.SessionID] = existing
		return
	}
	meta := catalog[cascade]
	if !filepath.IsAbs(s.Cwd) {
		cold, ok := r.diskRow(r.dataFor(cascade), cascade, meta)
		if !ok {
			return
		}
		cold.SessionID = s.SessionID
		s = proto.Session(cold.sessionRow)
	} else if user, exported, _ := firstInput(r.dataFor(cascade), cascade); exported && !user || !exported && !hasNativeStore(r.dataFor(cascade), cascade) {
		return
	}
	canonical := "agy-" + cascade
	if existing, ok := r.findSessionLocked(canonical); ok {
		if existing.discovered && r.pending[existing.SessionID] == nil {
			s.Title, s.UpdatedAt = existing.Title, existing.UpdatedAt
			delete(r.sessions, existing.SessionID)
			delete(r.live, existing.SessionID)
		} else {
			if !slices.Contains(existing.Aliases(), s.SessionID) {
				existing.SetAliases(append(slices.Clip(existing.Aliases()), s.SessionID))
				r.sessions[existing.SessionID] = existing
			}
			return
		}
	}
	s.StartedByPersona = true
	s.Archived = s.Archived || nativeArchived(meta)
	if s.SessionID != canonical {
		s.SetAliases([]string{canonical})
	}
	r.sessions[s.SessionID] = row{sessionRow: sessionRow(s), nativeRow: nativeRow{Conversation: cascade}}
}

func (r *Runtime) refreshInventory(ctx context.Context) ([]row, error) {
	if r.cfg.Data == "" {
		return nil, nil
	}
	r.inventoryMu.Lock()
	defer r.inventoryMu.Unlock()
	r.mu.Lock()
	epoch, draining := r.inventoryEpoch, r.draining
	r.mu.Unlock()
	if draining {
		return nil, errInventoryChanged
	}
	catalog, err := r.diskCatalog(ctx)
	var known []KnownSession
	if r.cfg.Known != nil {
		known = r.cfg.Known()
	}
	rows := r.discoverDisk(r.cfg.Data, catalog)
	eligible := make(map[string]row, len(rows))
	for _, s := range rows {
		eligible[s.Conversation] = s
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A release can race the disk read, including a whole drain and rollback.
	if epoch != r.inventoryEpoch {
		return nil, errInventoryChanged
	}
	dirty := false
	for _, k := range known {
		r.attachKnownLocked(k, catalog)
		if s, exists := r.sessions[k.Session.SessionID]; exists && k.Main && (!s.Main || k.Window > 0 && s.Window != k.Window) {
			s.Main = true
			s.Window = cmp.Or(k.Window, s.Window)
			r.sessions[k.Session.SessionID] = s
			dirty = true
		}
	}
	if err != nil {
		return nil, err
	}
	r.inventoryReady = true
	claimed := r.claimedConversationsLocked()
	for id, s := range r.sessions {
		if running(s) || r.pending[id] != nil {
			continue
		}
		if s.IsSubagent && r.live[s.ParentSessionID] != nil {
			continue
		}
		if !s.StartedByPersona && !s.IsSubagent && s.Conversation != "" && id == "agy-"+s.Conversation && claimed[s.Conversation] {
			delete(r.sessions, id)
			delete(r.live, id)
			dirty = dirty || !s.discovered
			continue
		}
		meta := catalog[s.Conversation]
		if !excludedConversation(meta) && s.StartedByPersona {
			if !s.ArchiveOverride && nativeArchived(meta) && !s.Archived {
				s.Archived, dirty = true, true
				r.sessions[id] = s
			}
			continue
		}
		candidate, ok := eligible[s.Conversation]
		if !ok {
			delete(r.sessions, id)
			delete(r.live, id)
			dirty = dirty || !s.discovered
			continue
		}
		archived := s.Archived || !s.ArchiveOverride && candidate.Archived
		if !s.discovered && (s.Cwd != candidate.Cwd || !s.UpdatedAt.Equal(candidate.UpdatedAt) || s.Archived != archived) {
			dirty = true
		}
		if candidate.UpdatedAt.After(s.UpdatedAt) {
			s.TurnError, s.TurnErrorCode, s.TurnErrorKind = "", "", ""
		}
		s.Cwd, s.UpdatedAt, s.Archived = candidate.Cwd, candidate.UpdatedAt, archived
		r.sessions[id] = s
	}
	if dirty {
		err = r.saveInventoryLocked()
	}
	cutoff := time.Now().Add(-diskDiscoverWindow)
	imported := 0
	for _, s := range rows {
		if imported == diskDiscoverMax || s.UpdatedAt.Before(cutoff) {
			break
		}
		if claimed[s.Conversation] {
			continue
		}
		if _, ok := r.findSessionLocked(s.SessionID); !ok {
			r.sessions[s.SessionID] = s
			imported++
		}
	}
	return rows, err
}

func (r *Runtime) claimedConversationsLocked() map[string]bool {
	claimed := make(map[string]bool, len(r.sessions)+len(r.natives))
	for _, s := range r.sessions {
		if s.ownsConversation() {
			claimed[s.Conversation] = true
		}
	}
	for id, n := range r.natives {
		if n == nil || n.conversation == "" {
			continue
		}
		if s, ok := r.sessions[id]; !ok || s.StartedByPersona || id != "agy-"+n.conversation {
			claimed[n.conversation] = true
		}
	}
	return claimed
}

func (r *Runtime) evictShadowLocked(owner row) (row, bool) {
	if !owner.ownsConversation() {
		return row{}, false
	}
	shadowID := "agy-" + owner.Conversation
	if shadowID == owner.SessionID {
		return row{}, false
	}
	other, ok := r.sessions[shadowID]
	if !ok || other.StartedByPersona || other.IsSubagent || running(other) || r.pending[shadowID] != nil {
		return row{}, false
	}
	delete(r.sessions, shadowID)
	delete(r.live, shadowID)
	return other, true
}

func (r *Runtime) findSessionLocked(id string) (row, bool) {
	if s, ok := r.sessions[id]; ok {
		return s, true
	}
	for _, s := range r.sessions {
		if id == "agy-"+s.Conversation || slices.Contains(s.Aliases(), id) {
			return s, true
		}
	}
	return row{}, false
}
