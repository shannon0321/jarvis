package node

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
)

// checkTurnUsage repairs the transcript and releases an idle process that still holds the bad estimate.
func (n *Node) checkTurnUsage(p *assistantProc) {
	path := n.transcriptPath(p.id)
	if path == "" {
		return
	}
	p.mu.Lock()
	from := p.usageChecked
	p.mu.Unlock()
	r, err := assistantrt.RepairUsage(path, from, time.Now)
	p.mu.Lock()
	p.usageChecked = r.End
	p.mu.Unlock()
	if err != nil {
		n.logger.Printf("assistant %s: repair the transcript's usage: %v", short(p.id), err)
		return
	}
	if r.Lines == 0 {
		return
	}
	n.logger.Printf("assistant %s: %d replies reported an impossible usage (up to %d tokens), set to 0 (copy: %s)", short(p.id), r.Lines, r.Largest, r.Backup)
	p.mu.Lock()
	tasks, busy := p.inventory.HasTasks(), p.busy
	p.mu.Unlock()
	if busy || tasks {
		// A message sent meanwhile is being answered, or its tasks would go with it: it stays, and the file is
		// repaired for its next start.
		return
	}
	n.mu.Lock()
	mine := n.procs[p.id] == p
	n.mu.Unlock()
	if !mine {
		return // a newer process took over: it read the file after this turn
	}
	n.stopAssistant(p.id)
}
