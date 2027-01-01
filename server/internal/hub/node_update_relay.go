package hub

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// A publisher can use the existing devices.call relay without requiring a new
// package selector in the manager that carries the node. No installation logic
// or arbitrary node method is exposed here.
type nodeUpdateRelayRequest struct {
	ManagerID  string          `json:"manager_id"`
	MachineUID string          `json:"machine_uid"`
	Executable string          `json:"executable"`
	OS         string          `json:"os"`
	Arch       string          `json:"arch"`
	Params     json.RawMessage `json:"params"`
}

func (h *Hub) nodeUpdateRelay(w http.ResponseWriter, r *http.Request) {
	methods := map[string]string{"info": "node.info", "sessions": "sessions.list", "digest": "file.chunk", "drain": nodeproto.MethodManagerDrain, "begin": "node.update.begin",
		"chunk": "node.update.chunk", "commit": "node.update.commit", "abort": "node.update.abort", "confirm": "node.update.confirm"}
	method, ok := methods[r.PathValue("action")]
	if !ok {
		writeErr(w, http.StatusNotFound, errors.New("unknown node update action"))
		return
	}
	var p nodeUpdateRelayRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, errors.New("expected one request object"))
		return
	}
	if p.ManagerID == "" || p.MachineUID == "" || !filepath.IsAbs(p.Executable) || p.OS == "" || p.Arch == "" {
		writeErr(w, http.StatusBadRequest, errors.New("explicit manager, machine UID, executable and platform are required"))
		return
	}
	mid := r.PathValue("mid")
	if (method == nodeproto.MethodManagerDrain || method == "file.chunk") && (p.ManagerID != devicesOwner || h.sourceOf(r) != sourceLoopback ||
		h.cfg.Token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+h.cfg.Token)) != 1) {
		writeErr(w, http.StatusForbidden, errors.New("local publisher required"))
		return
	}
	m := h.localMachine(mid)
	if m == nil {
		writeErr(w, http.StatusNotFound, errors.New("unknown machine"))
		return
	}
	if h.machineOwner(mid) != p.ManagerID {
		writeErr(w, http.StatusConflict, errors.New("machine owner changed"))
		return
	}
	ctx, cancel := context.WithTimeout(withCaller(r.Context(), p.ManagerID), 45*time.Second)
	defer cancel()
	var info proto.NodeInfo
	if err := m.call(ctx, "node.info", map[string]any{}, &info); err != nil {
		callErr(w, err)
		return
	}
	if info.MachineUID != p.MachineUID || info.Executable != p.Executable || info.OS != p.OS || info.Arch != p.Arch || h.machineOwner(mid) != p.ManagerID {
		writeErr(w, http.StatusConflict, errors.New("node identity changed"))
		return
	}
	if !info.NodeUpdate || !slices.Contains(info.Capabilities, nodeproto.NodeUpdate) {
		writeErr(w, http.StatusConflict, errors.New("resident node does not support transactional updates"))
		return
	}
	if method == "node.info" {
		writeJSON(w, info)
		return
	}
	params := p.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(params)), "{") || !json.Valid(params) {
		writeErr(w, http.StatusBadRequest, errors.New("params must be an object"))
		return
	}
	if method == "sessions.list" && string(params) != "{}" {
		writeErr(w, http.StatusBadRequest, errors.New("sessions takes no parameters"))
		return
	}
	if method == "file.chunk" {
		if string(params) != "{}" {
			writeErr(w, http.StatusBadRequest, errors.New("digest takes no parameters"))
			return
		}
		digest, err := m.executableDigest(ctx, info)
		if err != nil {
			callErr(w, err)
			return
		}
		writeJSON(w, digest)
		return
	}
	if method == nodeproto.MethodManagerDrain {
		if string(params) != "{}" || !slices.Contains(info.Capabilities, nodeproto.ManagerDrain) {
			writeErr(w, http.StatusConflict, errors.New("expected a drain-capable resident and an empty request"))
			return
		}
		m.mu.Lock()
		at := m.connectedAt
		m.mu.Unlock()
		window, _, err := h.peerWindow(mid, info, at)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		params, _ = json.Marshal(window)
	}
	var out json.RawMessage
	if err := m.call(ctx, method, params, &out); err != nil {
		callErr(w, err)
		return
	}
	writeJSON(w, out)
}

// executableDigest streams only the installed path attested by node.info.
// Its bytes stay behind the existing file policy and never enter the reply.
func (m *Machine) executableDigest(ctx context.Context, info proto.NodeInfo) (map[string]any, error) {
	m.mu.Lock()
	at := m.connectedAt
	m.mu.Unlock()
	get := func(p proto.FileChunkRequest) (*proto.FileChunk, error) {
		var out proto.FileChunk
		if err := m.call(ctx, "file.chunk", p, &out); err != nil {
			return nil, err
		}
		if out.Path != info.Executable {
			return nil, errors.New("node executable path changed")
		}
		return &out, nil
	}
	p := proto.FileChunkRequest{Path: info.Executable}
	meta, err := get(p)
	if err != nil {
		return nil, err
	}
	if meta.Size <= 0 || meta.Revision == "" || info.Version == "" || info.Program == "" || at.IsZero() {
		return nil, errors.New("incomplete node executable metadata")
	}
	p.Revision = meta.Revision
	sum := sha256.New()
	reader := &remoteFileReader{get: get, request: p, size: meta.Size}
	if _, err := io.Copy(sum, reader); err != nil {
		return nil, err
	}
	last, err := get(p)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if last.Size != meta.Size || last.Revision != meta.Revision || !m.connected || !m.online || !m.warmUntil.IsZero() || !at.Equal(m.connectedAt) ||
		info.MachineUID != m.info.MachineUID || info.Executable != m.info.Executable || info.Version != m.info.Version || info.Program != m.info.Program {
		return nil, errors.New("node changed while reading its executable")
	}
	return map[string]any{"machine_id": m.cfg.ID, "machine_uid": info.MachineUID, "program": info.Program, "executable": info.Executable,
		"version": info.Version, "connected_at": at, "revision": meta.Revision, "size": meta.Size, "sha256": hex.EncodeToString(sum.Sum(nil))}, nil
}

type peerViolation struct {
	UID       string    `json:"machine_uid"`
	Connected time.Time `json:"connected_at"`
	Reason    string    `json:"reason"`
}

func (f *fleet) observeEpoch(epoch uint64) {
	if epoch > f.epoch {
		f.epoch = epoch
		f.violations = make(map[string]peerViolation)
	}
}

// The requesting connection is identified by the transport, never by a
// caller-supplied machine ID. Exclusion needs no grant or local journal.
func (m *Machine) managerAdmission() (any, error) {
	m.mu.Lock()
	info, at := m.info, m.connectedAt
	m.mu.Unlock()
	w, excluded, err := m.hub.peerWindow(m.cfg.ID, info, at)
	if err != nil {
		return nil, err
	}
	return map[string]bool{"admitted": !excluded && w.Pin == nil}, nil
}

// A late connection cannot appoint itself a participant. Keep its violation
// for the publisher even if it disappears before the next inventory read.
func (h *Hub) peerWindow(mid string, info proto.NodeInfo, at time.Time) (update.ManagerWindow, bool, error) {
	w := update.ManagerWindow{Machine: mid, ManagerPeer: update.ManagerPeer{UID: info.MachineUID}}
	state, err := update.ReadSourceState(h.cfg.dir)
	if err != nil || state == nil || state.Pending == nil {
		return w, false, err
	}
	p := state.Pending
	if p.ManagerPeers == nil || p.Epoch == 0 || mid == p.LocalNode || p.Child || !slices.Contains(p.Changed, "manager") {
		return w, false, nil
	}
	peer, exists := p.ManagerPeers[mid]
	reason := ""
	switch {
	case !slices.Contains(info.Capabilities, nodeproto.ManagerDrain):
		reason = "legacy_unfenced"
	case !exists:
		reason = "unapproved"
	case peer.UID != info.MachineUID || peer.Pin == nil || peer.Pin.Version != info.Version:
		reason = "identity_changed"
	default:
		w.Epoch, w.Phase, w.ManagerPeer = p.Epoch, p.Phase, peer
		return w, false, nil
	}
	h.fleet.mu.Lock()
	h.fleet.observeEpoch(p.Epoch)
	if h.fleet.epoch == p.Epoch {
		if _, seen := h.fleet.violations[mid]; !seen || reason == "legacy_unfenced" {
			h.fleet.violations[mid] = peerViolation{info.MachineUID, at, reason}
		}
	}
	h.fleet.mu.Unlock()
	g := p.ManagerRelease
	released := p.ResidentSettled || g != nil && p.ManagerDrain != nil && g.Resident == p.ManagerDrain.Resident && g.Connection != "" &&
		(p.Phase == "reverting" || p.Phase == "verifying" && g.Connection != p.ManagerDrain.Connection)
	return w, !released, nil
}

func (h *Hub) nodeUpdateRelayRoutes(api *http.ServeMux) {
	api.HandleFunc("POST /api/v1/machines/{mid}/node-update/{action}", h.nodeUpdateRelay)
}
