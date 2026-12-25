package claude

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ModelRecordMost is how much of the transcript past the typing is read for the switch's record: more than that
// written since and the record is not looked for any more.
const ModelRecordMost = 4 << 20

// ModelRecorded: Claude Code wrote this switch into the transcript at path since offset: the command with its
// argument, then its output line "Set model to …", which it writes when it runs the command, whatever the screen
// shows. read is false when the transcript could not be read (looked at again), or holds more than ModelRecordMost
// since offset.
func ModelRecorded(path string, offset int64, model string) (recorded, read bool) {
	if path == "" {
		return false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false, false
	}
	added, err := io.ReadAll(io.LimitReader(f, ModelRecordMost+1))
	if err != nil || len(added) > ModelRecordMost {
		return false, false
	}
	return ModelRecordIn(added, model), true
}

// ModelRecordIn: added, what a transcript got since a `/model <model>` was typed, records that command as carried
// out. The argument ties the record to this switch, and the output must be that command's own: the first one after
// it, before any other command (a refused switch followed by another the user typed is not this one made).
func ModelRecordIn(added []byte, model string) bool {
	i := bytes.LastIndex(added, []byte("<command-args>"+model+"</command-args>"))
	if i < 0 {
		return false
	}
	rest := added[i+1:]
	out := bytes.Index(rest, []byte("<local-command-std"))
	if out < 0 {
		return false
	}
	if next := bytes.Index(rest, []byte("<command-name>")); next >= 0 && next < out {
		return false
	}
	return bytes.HasPrefix(rest[out:], []byte("<local-command-stdout>Set model to"))
}

// ModelCommand is the line typed into Claude Code to switch the session to model: an id from the agent's own list
// (aliases such as opus, a full id, a bracketed variant like opus[1m], a gateway's provider/model) or one the user
// typed, held to the rule every model is (proto.ValidModelID, #1644). An empty model would open the picker, a model
// with spaces or a leading dash would be more than one word, so none of them is built.
func ModelCommand(model string) (string, error) {
	model = strings.TrimSpace(model)
	if !proto.ValidModelID(model) {
		return "", fmt.Errorf("invalid model %q", model)
	}
	return "/model " + model, nil
}

// ModelOutcome reads what Claude Code printed after `/model <model>`: "Set model to …" is the change; a refusal is
// returned with its words; anything else (the command still in the box, a picker) is not claimed as done.
func ModelOutcome(screen, model string) error {
	flat := strings.Join(strings.Fields(screen), " ")
	// Only what follows the command we typed counts: an earlier switch's line stays on screen.
	if i := strings.LastIndex(flat, "/model "+model); i >= 0 {
		flat = flat[i:]
	}
	if strings.Contains(flat, "Set model to") {
		return nil
	}
	for _, bad := range []string{"not found", "Invalid model", "invalid model", "Unknown model", "not available", "does not exist"} {
		if strings.Contains(flat, bad) {
			return fmt.Errorf("Claude Code 没接受这个模型（%s），请在终端里确认", model)
		}
	}
	return ModelUnconfirmed{Model: model}
}

// ModelUnconfirmed is ModelOutcome's answer when the screen shows neither the change nor a refusal.
type ModelUnconfirmed struct{ Model string }

func (e ModelUnconfirmed) Error() string {
	return fmt.Sprintf("模型可能没切到 %s，请在终端里确认", e.Model)
}
