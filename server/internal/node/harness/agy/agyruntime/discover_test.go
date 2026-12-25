package agyruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func fixtureMetadata(cwd string, at time.Time) diskMetadata {
	return diskMetadata{
		LastModified: at.Format(time.RFC3339Nano),
		Summary:      &diskSummary{Title: "Fixture", Steps: 2, WorkspaceURIs: []string{cwd}},
	}
}

func writeInventoryCache(t *testing.T, data string, catalog map[string]diskMetadata) {
	t.Helper()
	content, err := json.Marshal(map[string]any{"conversations": catalog})
	if err != nil {
		t.Fatal(err)
	}
	writeInventoryFile(t, filepath.Join(data, "cache", "conversation_metadata.json"), string(content))
}

func writeInventoryFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeInventoryTranscript(t *testing.T, data, id, firstStep string) {
	t.Helper()
	log := filepath.Join(data, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	writeInventoryFile(t, log, firstStep+"\n")
}

const ownerInput = `{"type":"USER_INPUT","source":"USER_EXPLICIT"}`

func TestInventoryRejectsOrphansInternalRunsAndChildrenAndKeepsArchives(t *testing.T) {
	t.Parallel()
	const orphan = "22222222-3333-4444-8555-666666666666"
	const internal = "33333333-4444-4555-8666-777777777777"
	const modelRun = "44444444-5555-4666-8777-888888888888"
	const child = "55555555-6666-4777-8888-999999999999"
	const noWorkspace = "66666666-7777-4888-8999-aaaaaaaaaaaa"
	const deleted = "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	const known = "88888888-9999-4aaa-8bbb-cccccccccccc"
	const reserved = "99999999-aaaa-4bbb-8ccc-dddddddddddd"
	root := t.TempDir()
	data := filepath.Join(root, "native")
	workspace := t.TempDir()
	at := time.Now().Add(-time.Hour)
	knownRow := proto.Session{SessionID: "agy-" + known, Agent: "agy", Cwd: root, Status: proto.StatusIdle, UpdatedAt: at}
	catalog := map[string]diskMetadata{}
	for _, cid := range []string{fixtureCascade, internal, modelRun, child, noWorkspace, deleted, reserved} {
		catalog[cid] = fixtureMetadata(workspace, at)
	}
	entry := catalog[fixtureCascade]
	entry.Archived = true
	catalog[fixtureCascade] = entry
	catalog[fixtureCascade].Summary.WorkspaceURIs = []string{root, workspace}
	entry = catalog[internal]
	entry.IsInternal = true
	catalog[internal] = entry
	entry = catalog[deleted]
	entry.Deleted = true
	catalog[deleted] = entry
	catalog[modelRun].Summary.AgentName = "persona-model-run"
	catalog[noWorkspace].Summary.WorkspaceURIs = []string{root}
	catalog[reserved].Summary.Steps = 0
	writeInventoryCache(t, data, catalog)
	for _, cid := range []string{fixtureCascade, orphan, internal, modelRun, noWorkspace, deleted, known} {
		writeInventoryTranscript(t, data, cid, ownerInput)
	}
	writeInventoryTranscript(t, data, child, `{"type":"SYSTEM_MESSAGE","source":"SYSTEM"}`)
	writeInventoryFile(t, filepath.Join(data, "conversations", reserved+".db"), "unused")

	cfg := RuntimeConfig{Data: data, Home: root, State: filepath.Join(root, "sessions.json"),
		Known: func() []KnownSession { return []KnownSession{{Session: knownRow, Conversation: known}} },
	}
	old := newTestRuntime(t, cfg)
	for _, cid := range []string{orphan, internal, modelRun, child, noWorkspace, deleted} {
		if err := old.update(row{sessionRow: sessionRow{SessionID: "agy-" + cid, Agent: "agy", Cwd: root, Status: proto.StatusIdle},
			nativeRow: nativeRow{Conversation: cid}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.syncState(); err != nil {
		t.Fatal(err)
	}
	r := newTestRuntime(t, cfg)
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.refreshInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(r.sessions) != 2 || !r.sessions["agy-"+known].StartedByPersona || !r.sessions["agy-"+fixtureCascade].Archived {
		t.Fatalf("unexpected reconciled inventory: %+v", r.sessions)
	}
	for _, cid := range []string{orphan, internal, modelRun, child, noWorkspace, deleted, reserved} {
		if _, err := r.lookup(t.Context(), "agy-"+cid); err == nil {
			t.Errorf("an ineligible cascade was recoverable on direct lookup: %s", cid)
		}
	}
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	clean := newTestRuntime(t, cfg)
	if err := clean.load(); err != nil || len(clean.sessions) != 1 || !clean.sessions["agy-"+known].StartedByPersona {
		t.Fatalf("persisted ghost rows survived reconciliation: %+v, %v", clean.sessions, err)
	}
	if _, err := runtimeCall(t, r, "session.unarchive", "agy-"+fixtureCascade, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.refreshInventory(t.Context()); err != nil || r.sessions["agy-"+fixtureCascade].Archived {
		t.Fatalf("discovery undid an explicit restore, %v", err)
	}
}

func TestAKnownMainConversationTakesTheWindowTheNodeSent(t *testing.T) {
	t.Parallel()
	const known = "88888888-9999-4aaa-8bbb-cccccccccccc"
	root := t.TempDir()
	data := filepath.Join(root, "native")
	at := time.Now().Add(-time.Hour)
	writeInventoryCache(t, data, map[string]diskMetadata{known: fixtureMetadata(root, at)})
	writeInventoryTranscript(t, data, known, ownerInput)
	knownRow := proto.Session{SessionID: "agy-" + known, Agent: "agy", Cwd: root, Status: proto.StatusIdle, UpdatedAt: at}
	window := uint32(1_000_000)
	r := newTestRuntime(t, RuntimeConfig{Data: data, Home: root, State: filepath.Join(root, "sessions.json"),
		Known: func() []KnownSession {
			return []KnownSession{{Session: knownRow, Conversation: known, Main: true, Window: window}}
		},
	})
	refresh := func() row {
		t.Helper()
		if _, err := r.refreshInventory(t.Context()); err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.sessions["agy-"+known]
	}
	if s := refresh(); !s.Main || s.Window != 1_000_000 {
		t.Fatalf("known main row = main:%v window:%d, want the 1000000 the node sent", s.Main, s.Window)
	}
	window = 0 // a node that recorded no window keeps the runtime's
	if s := refresh(); !s.Main || s.Window != 1_000_000 {
		t.Fatalf("known main row without a node window = main:%v window:%d", s.Main, s.Window)
	}
	window = 600_000
	if s := refresh(); !s.Main || s.Window != 600_000 {
		t.Fatalf("known main row after the setting changed = main:%v window:%d", s.Main, s.Window)
	}
}

func TestSQLiteMembershipSupersedesStaleMetadataAndRetainsDatabaseOnlyHistory(t *testing.T) {
	t.Parallel()
	const stale = "22222222-3333-4444-8555-666666666666"
	root := t.TempDir()
	workspace := t.TempDir()
	at := time.Now().Add(-time.Hour)
	writeInventoryCache(t, root, map[string]diskMetadata{stale: fixtureMetadata(workspace, at)})
	writeInventoryTranscript(t, root, stale, ownerInput)
	writeInventoryTranscript(t, root, fixtureCascade, ownerInput)
	writeInventoryFile(t, filepath.Join(root, "conversation_summaries.db"), "fixture")
	uris, err := json.Marshal([]string{workspace})
	if err != nil {
		t.Fatal(err)
	}
	r := newTestRuntime(t, RuntimeConfig{Data: root, Home: root, State: filepath.Join(root, "sessions.json"),
		QuerySQLite: func(_ context.Context, path, sql string, into any) error {
			if filepath.Base(path) != "conversation_summaries.db" {
				t.Fatalf("unexpected catalog %s", path)
			}
			if strings.Contains(sql, "pragma_table_info") {
				return json.Unmarshal([]byte(`[{"name":"archived"},{"name":"is_internal"}]`), into)
			}
			if !strings.Contains(sql, "archived") || !strings.Contains(sql, "is_internal") {
				t.Fatalf("archive or internal columns omitted: %s", sql)
			}
			*into.(*[]summaryRecord) = []summaryRecord{{ID: fixtureCascade, Steps: 2, Archived: 1,
				Title: "Older conversation", Updated: at.Format(time.RFC3339Nano), Workspaces: string(uris)}}
			return nil
		},
	})
	rows, err := r.refreshInventory(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Conversation != fixtureCascade || !rows[0].Archived {
		t.Fatalf("authoritative catalog = %+v, %v", rows, err)
	}
}

func TestManagedAgySessionEvictsInnerMirrorAcrossActiveAndArchivedWhileKeepingExternal(t *testing.T) {
	t.Parallel()
	const innerManaged = "11111111-2222-4333-8444-555555555555"
	const innerArchived = "22222222-3333-4444-8555-666666666666"
	const externalConv = "33333333-4444-4555-8666-777777777777"
	root := t.TempDir()
	workspace := t.TempDir()
	data := filepath.Join(root, "data")
	at := time.Now().Add(-time.Hour)
	writeInventoryCache(t, data, map[string]diskMetadata{
		innerManaged:  fixtureMetadata(workspace, at),
		innerArchived: fixtureMetadata(workspace, at),
		externalConv:  fixtureMetadata(workspace, at),
	})
	for _, conv := range []string{innerManaged, innerArchived, externalConv} {
		writeInventoryTranscript(t, data, conv, ownerInput)
	}
	r := newTestRuntime(t, RuntimeConfig{Data: data, Home: root, State: filepath.Join(root, "sessions.json")})
	// Pre-populate a pre-existing shadow mirror row on disk/memory before managed restore/persist.
	r.mu.Lock()
	r.sessions["agy-"+innerManaged] = row{
		sessionRow: sessionRow(proto.Session{SessionID: "agy-" + innerManaged, Agent: "agy", Cwd: root, Status: proto.StatusIdle, UpdatedAt: at}),
		nativeRow:  nativeRow{Conversation: innerManaged},
	}
	managed := row{
		sessionRow: sessionRow(proto.Session{SessionID: "agy-persona-active", Agent: "agy", Cwd: root, Status: proto.StatusIdle, StartedByPersona: true, UpdatedAt: at}),
		nativeRow:  nativeRow{Conversation: innerManaged},
	}
	archived := row{
		sessionRow: sessionRow(proto.Session{SessionID: "agy-persona-archived", Agent: "agy", Cwd: root, Status: proto.StatusIdle, StartedByPersona: true, Archived: true, UpdatedAt: at}),
		nativeRow:  nativeRow{Conversation: innerArchived},
	}
	if err := r.persistLocked(managed); err != nil {
		r.mu.Unlock()
		t.Fatal(err)
	}
	r.restoreLocked(archived.SessionID, archived)
	r.mu.Unlock()

	if _, err := r.refreshInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, leaked := r.sessions["agy-"+innerManaged]; leaked {
		t.Fatal("active managed session leaked inner mirror row")
	}
	if _, leaked := r.sessions["agy-"+innerArchived]; leaked {
		t.Fatal("archived managed session leaked inner mirror row")
	}
	if _, ok := r.sessions["agy-"+externalConv]; !ok {
		t.Fatal("real external AGY session was hidden")
	}
	activeRow := r.sessions["agy-persona-active"]
	if got := activeRow.Aliases(); !slices.Equal(got, []string{"agy-" + innerManaged}) {
		t.Fatalf("active managed aliases = %v, want [agy-%s]", got, innerManaged)
	}
	archivedRow := r.sessions["agy-persona-archived"]
	if got := archivedRow.Aliases(); !slices.Equal(got, []string{"agy-" + innerArchived}) {
		t.Fatalf("archived managed aliases = %v, want [agy-%s]", got, innerArchived)
	}
}

// A path into one conversation's brain as an Antigravity session names it, under ~/.gemini/antigravity-cli/brain/<id>/
// (the isolated profile it runs on) or the same under the node's home, is that conversation's brain in the store the
// node keeps it in: Persona's for the sessions it hosts, the home's own for a terminal conversation (no mapping then),
// or a data folder set elsewhere. A file that is only where it is named, because another Agent left it there, is that file.
// Anything else is no conversation's path: another folder of the profile, a name that is no conversation id, a name that
// climbs out of the brain, a relative path.
func TestBrainPathIsTheNamedConversationsOwnFolder(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home, managed := filepath.Join(base, "home"), filepath.Join(base, "node", "agy-language-server", "history")
	data := filepath.Join(home, ".gemini", "antigravity-cli")
	hosted, native := "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", "1b2c3d4e-5f6a-4b7c-8d9e-0f1a2b3c4d5e"
	writeInventoryFile(t, filepath.Join(data, "conversations", native+".db"), "fixture")
	brain := filepath.Join(data, "brain")
	mapped, root, ok := BrainPath(filepath.Join(brain, hosted, "walkthrough.md"), home, data, managed)
	if want := filepath.Join(managed, "brain", hosted); !ok || root != want || mapped != filepath.Join(want, "walkthrough.md") {
		t.Fatalf("hosted: %q %q %v", mapped, root, ok)
	}
	if mapped, root, ok := BrainPath(filepath.Join(brain, hosted), home, data, managed); !ok || mapped != root {
		t.Fatalf("the hosted conversation's folder: %q %q %v", mapped, root, ok)
	}
	elsewhere := filepath.Join(base, "config-dir")
	writeInventoryFile(t, filepath.Join(elsewhere, "conversations", native+".db"), "fixture")
	if mapped, root, ok := BrainPath(filepath.Join(brain, native, "task.md"), home, elsewhere, managed); !ok ||
		root != filepath.Join(elsewhere, "brain", native) || mapped != filepath.Join(root, "task.md") {
		t.Fatalf("a data folder set elsewhere: %q %q %v", mapped, root, ok)
	}
	left, both := filepath.Join(brain, hosted, "scratch", "report.md"), filepath.Join(brain, hosted, "scratch", "plan.md")
	for _, file := range []string{left, both, filepath.Join(managed, "brain", hosted, "scratch", "plan.md")} {
		writeInventoryFile(t, file, "fixture")
	}
	if mapped, _, ok := BrainPath(both, home, data, managed); !ok || mapped != filepath.Join(managed, "brain", hosted, "scratch", "plan.md") {
		t.Fatalf("a file of the conversation's own: %q %v", mapped, ok)
	}
	for _, p := range []string{
		left,                                     // written there by an Agent outside the conversation
		filepath.Join(brain, native, "task.md"),  // a terminal conversation: the home's own folder
		filepath.Join(data, "settings.json"),     // the profile, not a conversation
		filepath.Join(brain, "notes", "task.md"), // no conversation id
		filepath.Join(brain, strings.ToUpper(hosted), "task.md"),     // ids are lowercase
		filepath.Join(brain, hosted, "..", "..", "settings.json"),    // climbs out of the brain
		filepath.Join(home, "work", hosted, "task.md"),               // elsewhere in the home
		filepath.Join(".gemini", "antigravity-cli", "brain", hosted), // relative
	} {
		if mapped, root, ok := BrainPath(p, home, data, managed); ok {
			t.Errorf("%s: %q %q", p, mapped, root)
		}
	}
	if _, _, ok := BrainPath(filepath.Join(brain, hosted, "task.md"), "", data, managed); ok {
		t.Error("no home, no mapping")
	}
}
