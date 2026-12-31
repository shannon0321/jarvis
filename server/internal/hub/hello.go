package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// health answers GET /api/v1/health, the one route without authentication.
func (h *Hub) health(w http.ResponseWriter, r *http.Request) {
	h.healthWithSource(w, r, h.sourceOf)
}

func (h *Hub) healthWithSource(w http.ResponseWriter, r *http.Request, sourceOf func(*http.Request) source) {
	port, fp := h.tlsPin()
	response := map[string]any{"ok": true, "hub_id": h.hubID(), "hub_name": h.hubName(), "tls_port": port, "fp": fp}
	src := sourceOf(r)
	if src != sourcePublic {
		response["version"], response["features"] = h.version, h.features()
		response["channel"], response["build"] = h.build.Channel, h.build.Number
		// The commit it was built from ("-dirty" after it with changes not committed; "" when the build did not say):
		// a task is deployed only once this contains its PR's merge commit (assistant deploy_check.go, #3205).
		response["commit"] = h.build.Commit
		response["protocol"], response["min_app_build"] = proto.Protocol, proto.MinAppBuild
		response["update"] = map[string]any{"confirmed": h.upd == nil || h.upd.isConfirmed()} // the watchdog waits for this
	}
	if src == sourceLoopback && h.cfg != nil && h.cfg.dir != "" {
		state := sourceStatus(h.cfg.dir)
		if state != nil {
			response["source_update"] = state
			if state["phase"] != "active" && state["phase"] != "partial" {
				response["update"] = map[string]any{"confirmed": false}
			}
		}
		if r.URL.Query().Has("source_probe") && h.cfg.Token != "" &&
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+h.cfg.Token)) == 1 {
			if state != nil {
				response["source_admission"] = h.sourceAdmission(r.Context(), state["epoch"])
			}
			response["source_inventory"] = h.sourceInventory()
			response["source_build_url"] = h.build.UpdateURL
			if store, ok := h.store.(*hubstore.Store); ok {
				if _, migrations, err := store.SnapshotSchema(r.Context()); err == nil && len(migrations) > 0 {
					response["hub_schema"] = migrations[len(migrations)-1].Version
				}
			}
		}
	}
	writeJSON(w, response)
}

// sourceAdmission witnesses an RPC admitted after the source epoch was read.
// Use the same read as the slot handshake, including for a predecessor service.
// Replacing a connection while the probe runs invalidates its answer.
func (h *Hub) sourceAdmission(ctx context.Context, epoch any) map[string]any {
	c := h.busConnOf(busAssistant)
	if c == nil || !c.ready.Load() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if c.peer.Call(ctx, assistantwire.MethodTools, struct{}{}, nil) != nil {
		return nil
	}
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if h.bus.current[busAssistant] != c || h.bus.stopping {
		return nil
	}
	return map[string]any{"epoch": epoch, "version": c.presence.Version, "since": c.presence.Since}
}

type sourceState struct {
	Epoch  uint64
	Active struct {
		Commit  string
		Partial bool
		Roles   map[string]struct{ Version string }
	}
	Pending *struct {
		Phase      string
		Candidate  struct{ Commit string }
		Managers   []string `json:"admit_managers"`
		HandoverBy int64    `json:"handover_by"`
	}
}

// expectedManagerBuilds uses the publisher's role receipt for both the warning
// and the pending admission fence. Unmanaged releases stamp a shared version.
func (h *Hub) expectedManagerBuilds() (builds []string, handover bool, err error) {
	version := h.version
	if h.cfg != nil && h.cfg.dir != "" {
		state, err := readSourceState(h.cfg.dir)
		switch {
		case err == nil:
			if p := state.Pending; p != nil && len(p.Managers) != 0 {
				return p.Managers, true, nil
			}
			role, split := state.Active.Roles["manager"]
			if !split {
				// An adopted single-binary generation has only a Hub role.
				role = state.Active.Roles["hub"]
			}
			version = role.Version
		case !errors.Is(err, os.ErrNotExist):
			return nil, false, err
		}
	}
	if version == "" || version == "dev" {
		return nil, false, nil
	}
	return []string{version}, false, nil
}

func readSourceState(root string) (sourceState, error) {
	var state sourceState
	data, err := os.ReadFile(filepath.Join(root, "releases", "hub", "source-state.json"))
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

// sourceStatus projects the executor's durable decision. The process commit
// remains the one linked into this binary even on web-only updates.
func sourceStatus(root string) map[string]any {
	state, err := readSourceState(root)
	if err != nil {
		return nil
	}
	phase, commit := "active", state.Active.Commit
	if state.Active.Partial {
		phase = "partial"
	}
	if p := state.Pending; p != nil {
		phase = p.Phase
		if phase == "verifying" || phase == "installing" {
			commit = p.Candidate.Commit
		}
	}
	return map[string]any{"epoch": state.Epoch, "phase": phase, "commit": commit}
}

// hello is the first message on every WebSocket. Fields added here must not reuse a key the iOS app decodes with a
// different type (its LiveConnection Envelope), or the whole hello is dropped there (AGENTS/protocol/protocol.md 1.2).
func (h *Hub) hello() map[string]any {
	port, fp := h.tlsPin()
	m := map[string]any{
		"type": "hello", "server_version": h.version, "client_id": randomHex(6), "features": h.features(),
		// Hub-authored trust markers, never merged from a manager's feature report: a session message's receipts
		// (send.go) and a to-do write's (todo_receipts.go). Legacy hubs reserve hello but can forward arbitrary
		// extension feature strings.
		proto.FeatureMessageSendState: proto.MessageSendStateVersion,
		proto.FeatureTodoSendState:    proto.TodoSendStateVersion,
		"channel":                     h.build.Channel, "build": h.build.Number, "protocol": proto.Protocol, "min_app_build": proto.MinAppBuild,
		"hub_id": h.hubID(), "hub_name": h.hubName(), "endpoints": h.endpointList(), "tls_port": port, "fp": fp,
		// The hubs of this hub's mesh group, itself included: only after authentication.
		"mesh": map[string]any{"hubs": h.meshHubs()},
		// Push grading switch (hub.ln_mode / push_grading): synced on hello and on switch toggles.
		"push_grading": h.push.pushGradingOn(),
		// the user's language (feature locale, locale.go)
		"locale": string(h.userLang()),
		// The pictures a message may carry (#12973): the clients size their pickers by them, the send routes check them.
		"image_limits":      proto.HubImageLimits,
		"attachment_upload": proto.AttachmentUpload{MaxBytes: proto.MaxUploadBytes, ChunkBytes: proto.UploadChunkBytes},
	}
	// The address the hub's own links use (hub.json public_url; the assistant's /s/…, /persona/…, /todos links, #2194): the
	// apps tell those links from other sites by it even when they reach the hub at another address (#2696). Only when set.
	if h.cfg == nil {
		return m
	}
	if u := strings.TrimRight(strings.TrimSpace(h.cfg.PublicURL), "/"); u != "" {
		m["public_url"] = u
	}
	return m
}
