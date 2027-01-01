package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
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
				h.observeClientCut(response)
			}
			response["source_inventory"], response["source_peers"], response["source_peers_revision"], response["source_peers_complete"] = h.attachedPeers()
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

// Serialise reading the source decision with applying it. A late probe
// cannot re-open a cut after the publisher registered withdrawal.
func (h *Hub) observeClientCut(response map[string]any) {
	h.clientProbe.Lock()
	defer h.clientProbe.Unlock()
	state, err := update.ReadSourceState(h.cfg.dir)
	if err != nil || state == nil || state.Pending == nil {
		return
	}
	p := state.Pending
	if p.ManagerPeers != nil && p.Epoch != 0 {
		h.fleet.mu.Lock()
		h.fleet.observeEpoch(p.Epoch)
		response["source_peer_epoch"], response["source_peer_violations"] = h.fleet.epoch, maps.Clone(h.fleet.violations)
		h.fleet.mu.Unlock()
	}
	if p.ManagerWatch == "" || p.ManagerDrain == nil || p.Epoch == 0 || p.Child {
		return
	}
	release := p.ManagerRelease
	granted := release != nil && release.Resident == p.ManagerDrain.Resident && release.Connection != "" &&
		(p.Phase == "reverting" || p.Phase == "verifying" && release.Connection != p.ManagerWatch)
	response["source_clients"] = h.sourceClients.Observe(p.Epoch, !granted && !p.ResidentSettled)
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
	Epoch   uint64
	Active  sourceGeneration
	Pending *struct {
		Phase      string
		Candidate  sourceGeneration
		Child      bool
		Managers   []string `json:"admit_managers"`
		HandoverBy int64    `json:"handover_by"`
	}
}

type sourceGeneration struct {
	Commit  string
	Partial bool
	Roles   map[string]struct{ Version string }
}

func (g sourceGeneration) managerVersion() string {
	if manager, ok := g.Roles["manager"]; ok {
		return manager.Version
	}
	// An adopted single-binary generation has only a Hub role.
	return g.Roles["hub"].Version
}

type managerBuildExpectation struct {
	versions    []string
	handover    bool
	sharedStamp bool
}

func (s sourceState) managerBuilds(hubVersion string) managerBuildExpectation {
	p := s.Pending
	if p == nil || len(p.Managers) == 0 {
		if version := s.Active.managerVersion(); version != "" && version != "dev" {
			return managerBuildExpectation{versions: []string{version}}
		}
		return managerBuildExpectation{}
	}
	if p.Child {
		activeHub, candidateHub := s.Active.Roles["hub"].Version, p.Candidate.Roles["hub"].Version
		if activeHub != candidateHub {
			// Each slot starts its own child. The admission list may already
			// point at the other slot, in either direction of the switch.
			switch hubVersion {
			case activeHub:
				return managerBuildExpectation{versions: []string{s.Active.managerVersion()}, handover: true}
			case candidateHub:
				return managerBuildExpectation{versions: []string{p.Candidate.managerVersion()}, handover: true}
			}
		}
	}
	return managerBuildExpectation{versions: p.Managers, handover: true}
}

func (h *Hub) expectedManagerBuilds() (managerBuildExpectation, error) {
	if h.cfg != nil && h.cfg.dir != "" {
		state, err := readSourceState(h.cfg.dir)
		switch {
		case err == nil:
			return state.managerBuilds(h.version), nil
		case !errors.Is(err, os.ErrNotExist):
			return managerBuildExpectation{}, err
		}
	}
	if h.version == "" || h.version == "dev" || update.IsSourceRoleVersion(h.version) {
		return managerBuildExpectation{}, nil
	}
	return managerBuildExpectation{versions: []string{h.version}, sharedStamp: true}, nil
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
