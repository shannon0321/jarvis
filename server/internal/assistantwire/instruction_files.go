package assistantwire

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	CodeInstructionFileConflict = "instruction_file_conflict"
	MaxInstructionNoteBytes     = 256 << 10
)

// NotesVersion is the Manager revision of the notes rendered in a directory.
// Its text can be older than the current settings while a conversation holds it.
type NotesVersion struct {
	Revision uint64 `json:"revision"`
	Text     string `json:"text"`
}

// InstructionSync is the optional assistant.prepare request for a capable Node.
// The existing rules fields carry the legacy rendering for first-time adoption.
type InstructionSync struct {
	SystemMD     string       `json:"system_md"`
	WorkSystemMD string       `json:"work_system_md,omitempty"`
	Rendered     NotesVersion `json:"rendered"`
	HoldLayout   bool         `json:"hold_layout,omitempty"`
	AcceptedFile string       `json:"accepted_file_sha256,omitempty"`
}

// NotesEdit proposes a change from the exact notes baseline loaded into the file.
type NotesEdit struct {
	BaseRevision uint64 `json:"base_revision"`
	BaseSHA256   string `json:"base_notes_sha256"`
	FileSHA256   string `json:"file_sha256"`
	Text         string `json:"text"`
}

type InstructionConflict struct {
	File           string `json:"file"`
	Reason         string `json:"reason"`
	BaseSHA256     string `json:"base_sha256,omitempty"`
	LocalSHA256    string `json:"local_sha256,omitempty"`
	RemoteSHA256   string `json:"remote_sha256,omitempty"`
	BaseRevision   uint64 `json:"base_revision,omitempty"`
	RemoteRevision uint64 `json:"remote_revision,omitempty"`
	RecoveryFile   string `json:"recovery_file,omitempty"`
}

// InstructionResult confirms preparation, or requests reconciliation before any
// instructions are written. A missing result belongs to the legacy protocol.
type InstructionResult struct {
	Edit     *NotesEdit           `json:"edit,omitempty"`
	Conflict *InstructionConflict `json:"conflict,omitempty"`
}

func InstructionSHA(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func NormalizeNotes(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}
