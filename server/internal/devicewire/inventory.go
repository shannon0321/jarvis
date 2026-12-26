package devicewire

import (
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// View is one machine with what its node said of itself (node.info). Its sessions are not in it: the extensions'
// code looks one up on every node event it takes (each port stream's data, ack and close), and copying every
// machine's list for that was 6.3 MB a lookup at 20 machines of 200 sessions (#3197).
type View struct {
	Summary
	Info proto.NodeInfo
}

// Summary is one machine for the assistant (assistantwire.Device).
type Summary struct {
	ID, Name, Kind, SSHHost, Home, DataDir, Trust string
	// HomeReal is Home with its links followed, when the node says it is another path (proto.NodeInfo.HomeReal).
	HomeReal string
	// Executable is the file its node runs from (proto.NodeInfo.Executable), as the node.info its connection began with
	// said: the same for as long as that connection lasts. "" from a node that does not say. The assistant names it to
	// the Agents there without asking the node again (assistant/task_handoff.go, nodeExecutable).
	Executable        string
	Online, Reachable bool
}

// Shown is how a machine's sessions are shown now, for a reader that takes them as the computer's word (the assistant's
// direction sessions). Listed: the list is one its node gave, on this connection or kept from before it (nil and none
// given on this connection is not known, as report has it). Until: until when the machine is shown as before while
// its node is away (the reconnect grace, a warm start after a restart, a resident's reload); zero when it is not.
type Shown struct {
	Listed bool
	Until  time.Time
}

// ErrNoMachine: no machine has the id.
var ErrNoMachine = errors.New("no such machine")

// LegacyCodexSessions selects the visible session IDs for a thread from a legacy companion inventory.
func LegacyCodexSessions(r io.Reader, thread string) []string {
	var rows []struct {
		Session  string `json:"session_id"`
		Thread   string `json:"thread"`
		Archived bool   `json:"archived"`
	}
	if json.NewDecoder(r).Decode(&rows) != nil {
		return nil
	}
	var ids []string
	for _, row := range rows {
		if row.Thread == thread && !row.Archived {
			ids = append(ids, row.Session)
		}
	}
	return ids
}
