package devices

import (
	"context"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (d *Devices) stopBackgroundTask(w http.ResponseWriter, r *http.Request, m *Machine) {
	if r.Header.Get(assistantwire.RoleHeader) != "full" {
		writeErrCode(w, http.StatusForbidden, proto.CodeReadOnly, i18n.Err("devices-background_tasks.read_only"))
		return
	}
	if !d.NodeAnnounced(m.cfg.ID, nodeproto.BackgroundTaskStop) {
		writeErrCode(w, http.StatusConflict, proto.CodeNodeOutdated, i18n.Err("devices-background_tasks.node_outdated"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var out map[string]bool
	if err := m.call(ctx, proto.MethodBackgroundTaskStop, proto.BackgroundTaskStopParams{SessionID: r.PathValue("sid"), TaskID: r.PathValue("task")}, &out); err != nil {
		apierr.Call(w, err)
		return
	}
	writeJSON(w, out)
}
