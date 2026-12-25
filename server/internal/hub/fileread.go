package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Old pages sent the whole Markdown destination as the path. Preserve an
// existing literal filename and only retry when the node says it is missing.
var previewLineSuffix = lazyre.New(`:([0-9]{1,7})(:[0-9]{1,5})?$`)

func (h *Hub) readFile(w http.ResponseWriter, r *http.Request, m *Machine) {
	q := r.URL.Query()
	path, cwd, stream := q.Get("path"), q.Get("cwd"), q.Get("stream") == "1"
	params := map[string]any{"path": path, "cwd": cwd, "offset": atoi(q.Get("offset")), "stream": stream}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var out json.RawMessage
	err := m.call(ctx, "file.read", params, &out)
	if apierr.FileReadMissing(err) {
		if s := previewLineSuffix.FindStringSubmatchIndex(path); s != nil && strings.Trim(path[s[2]:s[3]], "0") != "" {
			params["path"] = path[:s[0]]
			err = m.call(ctx, "file.read", params, &out)
		}
	}
	if err == nil && stream && streamedScript(ctx, m, cwd, out) {
		params["stream"] = false
		err = m.call(ctx, "file.read", params, &out)
	}
	if err != nil {
		if !apierr.WriteFileReadError(w, err) {
			h.machineFileCallErr(w, r, err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(out)
}

// A node before #7974 can label a text file as a transport stream.
func streamedScript(ctx context.Context, m *Machine, cwd string, read json.RawMessage) bool {
	probe, ok := proto.FileReadScriptProbe(read, cwd)
	var head proto.FileChunk
	return ok && m.call(ctx, "file.chunk", probe, &head) == nil && proto.ScriptOrStream(head.Data) == proto.MimeTypeScript
}
