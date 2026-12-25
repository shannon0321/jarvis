package instructionfiles

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func fixture(t *testing.T) (*Store, Files) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the Node does not negotiate instruction sync on this platform")
	}
	return New(t.TempDir(), t.Logf), Files{
		Dir: t.TempDir(), LegacyMD: "# Old rendering\n\nOriginal note\n",
		SystemMD: "# System rules\n\nPlugin instructions\n", Heading: "## About the user",
		Sync: &assistantwire.InstructionSync{Rendered: assistantwire.NotesVersion{Revision: 3, Text: "Original note"}},
	}
}

func prepare(t *testing.T, store *Store, in Files) *Prepared {
	t.Helper()
	out, err := store.Prepare(in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, in Files, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(in.Dir, name), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, in Files, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(in.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstructionSyncMigratesMatchingLegacyAndKeepsFileIdentity(t *testing.T) {
	store, in := fixture(t)
	write(t, in, agents, in.LegacyMD)
	write(t, in, claude, importFile)
	if result := prepare(t, store, in); result.Conflict != nil || result.Edit != nil {
		t.Fatalf("adoption: %#v", result)
	}
	path := filepath.Join(in.Dir, agents)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	body := contents(t, in, agents)
	if !strings.Contains(body, "Plugin instructions\n\n## About the user") ||
		!strings.HasSuffix(body, startMarker+"\nOriginal note\n"+endMarker+"\n") {
		t.Fatalf("expected notes to be last: %q", body)
	}
	if again := prepare(t, &Store{path: store.path}, in); again.Conflict != nil || again.Edit != nil {
		t.Fatalf("repeat after reopening: %#v", again)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("an equal file was replaced: %v", err)
	}
}

func TestInstructionSyncFoldsEOFIntoNotesAndAcknowledgesExactFile(t *testing.T) {
	store, in := fixture(t)
	frozen := prepare(t, store, in).Markdown
	// An editor can change the block and append at EOF in the same save.
	changed := strings.Replace(frozen, "\nOriginal note\n", "\nEdited note\r\n", 1) + "\r\n\r\nOne more rule\r\n"
	write(t, in, agents, changed)
	reopened := &Store{path: store.path}
	first := prepare(t, reopened, in).Edit
	if first == nil || first.Text != "Edited note\n\nOne more rule" || first.BaseRevision != 3 ||
		first.BaseSHA256 != assistantwire.InstructionSHA("Original note") ||
		first.FileSHA256 != assistantwire.InstructionSHA(changed) || contents(t, in, agents) != changed {
		t.Fatalf("proposal: %#v", first)
	}
	if again := prepare(t, reopened, in).Edit; again == nil || *again != *first {
		t.Fatalf("lost response must present the same proposal: %#v", again)
	}
	in.Sync.AcceptedFile = first.FileSHA256
	newer := changed + "Concurrent note.\n"
	write(t, in, agents, newer)
	if result := prepare(t, reopened, in); result.Edit == nil || result.Edit.Text != first.Text+"\nConcurrent note." ||
		contents(t, in, agents) != newer {
		t.Fatalf("an old ACK changed a new editor save: %#v", result)
	}
	write(t, in, agents, changed)
	if result := prepare(t, reopened, in); result.Conflict != nil || result.Edit != nil || result.Markdown != frozen {
		t.Fatalf("confirmed edit did not restore the pinned rendering: %#v", result)
	}
	in.Sync.AcceptedFile = ""
	in.Sync.Rendered = assistantwire.NotesVersion{Revision: 4, Text: first.Text}
	if result := prepare(t, reopened, in); result.Edit != nil || result.Conflict != nil {
		t.Fatalf("updated remote notes: %#v", result)
	}
	if got := contents(t, in, agents); !strings.HasSuffix(got, "Edited note\n\nOne more rule\n"+endMarker+"\n") {
		t.Fatalf("notes did not fold into the canonical block: %q", got)
	}
}

func TestInstructionSyncRestoresManagedRules(t *testing.T) {
	for _, tc := range []struct {
		name, local string
		adopted     bool
		legacyHeld  bool
	}{
		{name: "unknown legacy", local: "Previous local rule"},
		{name: "edited prefix", local: "Changed system instructions\r\n", adopted: true},
		{name: "deleted", adopted: true},
		{name: "held legacy", local: "Local save during a live conversation", adopted: true, legacyHeld: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, in := fixture(t)
			managed, _ := document(in.SystemMD, in.Heading, in.Sync.Rendered.Text)
			if tc.legacyHeld {
				in.Sync.HoldLayout = true
				write(t, in, agents, in.LegacyMD)
				managed = in.LegacyMD
			}
			if tc.adopted {
				prepare(t, store, in)
			}
			if tc.local != "" {
				write(t, in, agents, tc.local)
			} else if err := os.Remove(filepath.Join(in.Dir, agents)); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				out := prepare(t, store, in)
				if out.Conflict != nil || out.Edit != nil || out.Markdown != managed || contents(t, in, agents) != managed {
					t.Fatalf("managed rules were not restored: %#v", out)
				}
			}
			const backup = agents + ".bak"
			if tc.local != "" {
				if got := contents(t, in, backup); got != tc.local {
					t.Fatalf("backup changed the external content: %q", got)
				}
			} else if _, err := os.Stat(filepath.Join(in.Dir, backup)); !os.IsNotExist(err) {
				t.Fatalf("unexpected backup of a deleted file: %v", err)
			}
		})
	}
}

func TestInstructionSyncLeavesLocalRulesWhenBackupFails(t *testing.T) {
	store, in := fixture(t)
	prepare(t, store, in)
	const local = "External rewrite"
	write(t, in, agents, local)
	if err := os.Mkdir(filepath.Join(in.Dir, agents+".bak"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Prepare(in); err == nil || contents(t, in, agents) != local {
		t.Fatalf("prepare did not preserve the local content on backup failure: %v", err)
	}
}

func TestInstructionSyncProtectsClaudeImport(t *testing.T) {
	for _, tc := range []struct{ name, local string }{
		{"edited", "Local Claude rules"},
		{"deleted", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, in := fixture(t)
			prepare(t, store, in)
			if tc.local != "" {
				write(t, in, claude, tc.local)
			} else if err := os.Remove(filepath.Join(in.Dir, claude)); err != nil {
				t.Fatal(err)
			}
			out := prepare(t, store, in)
			if out.Conflict == nil || out.Conflict.Reason != "managed_file_changed" || out.Conflict.File != claude || out.Edit != nil {
				t.Fatalf("expected a safe conflict: %#v", out)
			}
			if tc.local == "" {
				if _, err := os.Stat(filepath.Join(in.Dir, claude)); !os.IsNotExist(err) {
					t.Fatalf("unexpectedly recreated %s: %v", claude, err)
				}
			} else if got := contents(t, in, claude); got != tc.local {
				t.Fatalf("overwrote the import: %q", got)
			}
		})
	}
}

func TestInstructionSyncOldManagerCannotOverwriteAnAdoptedFile(t *testing.T) {
	store, in := fixture(t)
	modern := in.Sync
	in.Sync = nil
	if legacy := prepare(t, store, in); legacy != nil {
		t.Fatalf("an unadopted directory should take the existing legacy writer: %#v", legacy)
	}
	write(t, in, agents, in.LegacyMD)
	in.Sync = modern
	frozen := prepare(t, store, in).Markdown
	in.Sync = nil
	if out := prepare(t, store, in); out.Conflict != nil || out.Markdown != frozen {
		t.Fatalf("old peer should leave adopted rules alone: %#v", out)
	}
	write(t, in, agents, frozen+"local note")
	if out := prepare(t, store, in); out.Conflict == nil || !strings.HasSuffix(contents(t, in, agents), "local note") {
		t.Fatalf("old peer did not get a conflict: %#v", out)
	}
}

func TestInstructionSyncRecoversAnInterruptedExchange(t *testing.T) {
	for _, localWon := range []bool{false, true} {
		store, in := fixture(t)
		before := prepare(t, store, in).Markdown
		in.Sync.Rendered = assistantwire.NotesVersion{Revision: 4, Text: "Remote change"}
		wanted, prefix := document(in.SystemMD, in.Heading, in.Sync.Rendered.Text)
		path := filepath.Join(store.path, assistantwire.InstructionSHA(in.Dir)+".json")
		state, err := load(path)
		if err != nil {
			t.Fatal(err)
		}
		staged, err := stage(in.Dir, wanted)
		if err != nil {
			t.Fatal(err)
		}
		state.Pending = &replacement{Name: agents, Stage: filepath.Base(staged), Before: assistantwire.InstructionSHA(before),
			Next: snapshot{SHA256: assistantwire.InstructionSHA(wanted), PrefixBytes: len(prefix), PrefixSHA256: assistantwire.InstructionSHA(prefix), Notes: in.Sync.Rendered}}
		if err := save(path, state); err != nil {
			t.Fatal(err)
		}
		local := before + "\nConcurrent editor save\n"
		if localWon {
			write(t, in, agents, local)
		}
		root, err := os.OpenRoot(in.Dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		if err := exchange(root, filepath.Base(staged), agents); err != nil {
			t.Fatal(err)
		}
		result := prepare(t, &Store{path: store.path}, in)
		if localWon {
			if result.Conflict == nil || result.Conflict.Reason != "changed_during_prepare" || contents(t, in, agents) != local {
				t.Fatalf("recovery lost a racing edit: %#v", result)
			}
		} else if result.Conflict != nil || contents(t, in, agents) != wanted {
			t.Fatalf("recovery failed to commit the staged version: %#v", result)
		}
	}
}

func TestInstructionNotesEscapeDelimiterLines(t *testing.T) {
	for _, text := range []string{"", endMarker, "Example:\n" + startMarker + "\n\\" + endMarker} {
		doc, prefix := document("system", "heading", text)
		parsed, ok := splitNotes(doc[len(prefix):])
		if !ok || parsed != text {
			t.Errorf("round trip %q: %q, %v", text, parsed, ok)
		}
	}
}

func TestInstructionSyncDefersLegacyLayoutUntilTheHoldReleases(t *testing.T) {
	store, in := fixture(t)
	write(t, in, agents, in.LegacyMD)
	write(t, in, claude, importFile)
	in.Sync.HoldLayout = true
	if out := prepare(t, store, in); out.Conflict != nil || out.Markdown != in.LegacyMD {
		t.Fatalf("adoption changed a live legacy prompt: %#v", out)
	}
	in.Sync.HoldLayout = false
	in.Sync.Rendered = assistantwire.NotesVersion{Revision: 4, Text: "Available after compaction"}
	in.LegacyMD = "# New legacy rendering"
	if out := prepare(t, &Store{path: store.path}, in); out.Conflict != nil ||
		!strings.HasSuffix(contents(t, in, agents), "Available after compaction\n"+endMarker+"\n") {
		t.Fatalf("stored legacy baseline did not allow adoption after compaction: %#v", out)
	}
}
