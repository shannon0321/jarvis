package rulefiles

import (
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

var ErrNotesAlreadyCurrent = errors.New("instruction notes already current")
var ErrNotesConflict = errors.New("instruction notes base changed")

// CheckEdit runs inside the Manager's profile write lock. Equal notes make a
// replay safe even after a lost acknowledgement. Otherwise both the exact
// content and revision must still match the Node's baseline.
func CheckEdit(current assistantwire.NotesVersion, edit assistantwire.NotesEdit) error {
	text := assistantwire.NormalizeNotes(current.Text)
	if text == edit.Text {
		return ErrNotesAlreadyCurrent
	}
	if current.Revision != edit.BaseRevision || assistantwire.InstructionSHA(text) != edit.BaseSHA256 {
		return ErrNotesConflict
	}
	return nil
}
