package mcpsources

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AndroidStatuses reads the approved built-in source's machine assignments. An absent observation leaves the
// machine's Android state unknown. The source brick remains the only owner of enablement.
func (d *Domain) AndroidStatuses(ctx context.Context, devices []assistantwire.Device) map[string]proto.AndroidStatus {
	st := d.deps.Store()
	if st == nil {
		return nil
	}
	brick, found, err := st.ExtensionBrick(ctx, db.BrickSource, nodeproto.AndroidSource)
	if err != nil || !found || brick.Paused || !brick.Approved() {
		return nil
	}
	var source struct {
		Transport string   `json:"transport"`
		Machines  []string `json:"machines"`
	}
	if json.Unmarshal([]byte(brick.Body), &source) != nil || source.Transport != "builtin" || len(source.Machines) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	out := make(map[string]proto.AndroidStatus)
	for _, device := range devices {
		id := device.ID
		if !device.Reachable || !slices.Contains(source.Machines, id) || d.deps.Canonical(id) != id ||
			d.deps.Work(id) || !d.deps.Announced(id, nodeproto.AndroidMCP) {
			continue
		}
		wg.Go(func() {
			var status proto.AndroidStatus
			req := proto.AndroidStatusRequest{Enabled: true}
			if d.deps.NodeCall(ctx, id, nodeproto.AndroidStatus, req, &status) == nil {
				mu.Lock()
				out[id] = status
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}
