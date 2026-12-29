package mcpsources

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AndroidStatuses reads the approved built-in source's machine assignments. An absent observation leaves the
// machine's Android state unknown. The source brick remains the only owner of enablement.
func (d *Domain) AndroidStatuses(ctx context.Context, devices []assistantwire.Device, machine string) ([]string, map[string]proto.AndroidStatus, error) {
	machines := []string{}
	out := make(map[string]proto.AndroidStatus)
	st := d.deps.Store()
	if st == nil {
		return machines, out, nil
	}
	brick, found, err := st.ExtensionBrick(ctx, managerstore.BrickSource, nodeproto.AndroidSource)
	if err != nil || !found || brick.Paused || !brick.Approved() {
		return machines, out, err
	}
	var source definition
	if err := json.Unmarshal([]byte(brick.Body), &source); err != nil {
		return machines, out, err
	}
	if source.Transport != builtin || len(source.Machines) == 0 {
		return machines, out, nil
	}
	machines = sorted(source.Machines)

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req := proto.AndroidStatusRequest{Enabled: true, Language: string(d.deps.Language(ctx))}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, device := range devices {
		id := device.ID
		if (machine != "" && id != machine) || !device.Online || !device.Reachable ||
			!slices.Contains(machines, id) || d.deps.Canonical(id) != id ||
			d.deps.Work(id) || !d.deps.Announced(id, nodeproto.AndroidMCP) {
			continue
		}
		wg.Go(func() {
			var status proto.AndroidStatus
			if d.deps.NodeCall(ctx, id, nodeproto.AndroidStatus, req, &status) == nil {
				mu.Lock()
				out[id] = status
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return machines, out, nil
}
