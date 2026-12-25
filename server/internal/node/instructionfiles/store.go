// Package instructionfiles owns the Node's on-disk instruction baselines.
package instructionfiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

const (
	agents       = "AGENTS.md"
	claude       = "CLAUDE.md"
	importFile   = "@AGENTS.md\n"
	maxFileBytes = 4 << 20
)

var errFileShape = errors.New("instruction path is not a supported regular file")

type snapshot struct {
	SHA256       string                     `json:"sha256"`
	PrefixSHA256 string                     `json:"prefix_sha256,omitempty"`
	PrefixBytes  int                        `json:"prefix_bytes,omitempty"`
	Notes        assistantwire.NotesVersion `json:"notes"`
}

type replacement struct {
	Name   string   `json:"name"`
	Stage  string   `json:"stage"`
	Before string   `json:"before_sha256"`
	Next   snapshot `json:"next"`
}

type baseline struct {
	Files   map[string]snapshot `json:"files"`
	Pending *replacement        `json:"pending,omitempty"`
}

// Store is used under the Node's existing assistant preparation lock. The state
// lives outside the prepared directory, independently of the launcher and CLI.
type Store struct {
	path string
	logf func(string, ...any)
}

func New(stateDir string, logf func(string, ...any)) *Store {
	return &Store{path: filepath.Join(stateDir, "instruction-files"), logf: logf}
}

type Prepared struct {
	assistantwire.InstructionResult
	Markdown string
}

type Files struct {
	Dir string
	// LegacyMD is the exact pre-sync rendering, including local SPACE.md.
	LegacyMD string
	SystemMD string
	Heading  string
	Sync     *assistantwire.InstructionSync
}

type diskFile struct {
	text string
	hash string
}

func read(root *os.Root, name string) (diskFile, error) {
	fi, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return diskFile{}, nil
	}
	if err != nil {
		return diskFile{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxFileBytes {
		return diskFile{}, errFileShape
	}
	f, err := root.OpenFile(name, os.O_RDONLY|readFlags, 0)
	if err != nil {
		return diskFile{}, err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return diskFile{}, err
	}
	if !os.SameFile(fi, got) || !got.Mode().IsRegular() {
		return diskFile{}, errFileShape
	}
	content, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return diskFile{}, err
	}
	if len(content) > maxFileBytes {
		return diskFile{}, errFileShape
	}
	return diskFile{string(content), assistantwire.InstructionSHA(string(content))}, nil
}

func conflict(name, reason, base, local, remote string) *Prepared {
	return &Prepared{InstructionResult: assistantwire.InstructionResult{Conflict: &assistantwire.InstructionConflict{
		File: name, Reason: reason, BaseSHA256: base, LocalSHA256: local, RemoteSHA256: remote,
	}}}
}

// Prepare checks both managed files before changing either. A nil result means
// the peer uses the legacy writer and this directory has never been adopted.
func (s *Store) Prepare(in Files) (*Prepared, error) {
	path := filepath.Join(s.path, assistantwire.InstructionSHA(filepath.Clean(in.Dir))+".json")
	state, err := load(path)
	if err != nil || state == nil && in.Sync == nil {
		return nil, err
	}
	root, err := os.OpenRoot(in.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if state == nil {
		state = &baseline{Files: make(map[string]snapshot)}
	}
	if state.Pending != nil {
		if result, err := recoverReplacement(root, path, state); result != nil || err != nil {
			return result, err
		}
	}

	agent, err := read(root, agents)
	if errors.Is(err, errFileShape) {
		return conflict(agents, "file_type_or_size", state.Files[agents].SHA256, "", ""), nil
	}
	if err != nil {
		return nil, err
	}
	importer, err := read(root, claude)
	if errors.Is(err, errFileShape) {
		return conflict(claude, "file_type_or_size", state.Files[claude].SHA256, "", ""), nil
	}
	if err != nil {
		return nil, err
	}

	importHash := assistantwire.InstructionSHA(importFile)
	if c, ok := state.Files[claude]; ok && importer.hash != c.SHA256 || !ok && importer.hash != "" && importer.hash != importHash {
		return conflict(claude, "managed_file_changed", c.SHA256, importer.hash, importHash), nil
	}

	// An older Manager can still prepare skills, but it cannot change an already
	// adopted rules file or acknowledge its local edits.
	old, adopted := state.Files[agents]
	if in.Sync == nil {
		if agent.hash != old.SHA256 {
			return conflict(agents, "managed_file_changed", old.SHA256, agent.hash, ""), nil
		}
		return &Prepared{Markdown: agent.text}, nil
	}
	target, prefix := document(in.SystemMD, in.Heading, in.Sync.Rendered.Text)
	next := snapshot{
		SHA256: assistantwire.InstructionSHA(target), PrefixSHA256: assistantwire.InstructionSHA(prefix),
		PrefixBytes: len(prefix), Notes: in.Sync.Rendered,
	}
	legacy := assistantwire.InstructionSHA(in.LegacyMD)
	if agent.hash != old.SHA256 && old.PrefixBytes > 0 && len(agent.text) >= old.PrefixBytes &&
		assistantwire.InstructionSHA(agent.text[:old.PrefixBytes]) == old.PrefixSHA256 {
		notes, ok := splitNotes(agent.text[old.PrefixBytes:])
		if ok && len(notes) <= assistantwire.MaxInstructionNoteBytes && utf8.ValidString(notes) &&
			in.Sync.AcceptedFile != agent.hash && notes != assistantwire.NormalizeNotes(old.Notes.Text) {
			return &Prepared{InstructionResult: assistantwire.InstructionResult{Edit: &assistantwire.NotesEdit{
				BaseRevision: old.Notes.Revision, BaseSHA256: assistantwire.InstructionSHA(assistantwire.NormalizeNotes(old.Notes.Text)),
				FileSHA256: agent.hash, Text: notes,
			}}}, nil
		}
	}
	if in.Sync.HoldLayout && (adopted && old.PrefixBytes == 0 || !adopted && agent.hash == legacy) {
		// Defer changing the layout for a live legacy conversation. Record
		// its actual baseline now so adoption can compare it after compaction.
		target = in.LegacyMD
		next = snapshot{SHA256: legacy, Notes: in.Sync.Rendered}
	}

	if err := os.MkdirAll(s.path, 0o700); err != nil {
		return nil, err
	}
	if result, err := replace(root, path, state, claude, importer.hash, importFile, snapshot{SHA256: importHash}); result != nil || err != nil {
		return result, err
	}
	if agent.hash != "" && agent.hash != next.SHA256 && agent.hash != old.SHA256 &&
		agent.hash != in.Sync.AcceptedFile && (adopted || agent.hash != legacy) {
		const backup = agents + ".bak"
		tmp, err := stageFile(root, agent.text)
		if err != nil {
			return nil, err
		}
		if err := root.Rename(tmp, backup); err != nil {
			root.Remove(tmp)
			return nil, err
		}
		if s.logf != nil {
			s.logf("assistant: backed up local instructions to %s", filepath.Join(in.Dir, backup))
		}
	}
	if result, err := replace(root, path, state, agents, agent.hash, target, next); result != nil || err != nil {
		return result, err
	}
	return &Prepared{Markdown: target}, nil
}

func load(path string) (*baseline, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state baseline
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("read instruction baseline: %w", err)
	}
	if state.Files == nil {
		return nil, errors.New("invalid instruction baseline")
	}
	return &state, nil
}

func save(path string, state *baseline) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temp, err := stage(filepath.Dir(path), string(data))
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	return os.Rename(temp, path)
}

func stage(dir, contents string) (string, error) {
	f, err := os.CreateTemp(dir, ".persona-instructions-*")
	if err != nil {
		return "", err
	}
	_, writeErr := io.WriteString(f, contents)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
