package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hubedge"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func nodePolicyRequest(t *testing.T, u *updater, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	u.routes(mux)
	path := "/api/v1/hub/update"
	if method == http.MethodPut {
		path += "/settings"
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestNodePolicySettingsPersistenceAndFallback(t *testing.T) {
	u, st, original := updaterWithStoredSettings(t)
	u.h.cfg.AutoUpdateNodes = new(true)
	if !u.nodesEnabled() {
		t.Fatal("unset persisted policy lost the startup opt-in")
	}
	for _, enabled := range []bool{false, true, false} {
		body, err := json.Marshal(map[string]bool{"auto_update_nodes": enabled})
		if err != nil {
			t.Fatal(err)
		}
		w := nodePolicyRequest(t, u, http.MethodPut, string(body))
		if w.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", w.Code, w.Body)
		}
		// A fresh updater loads the persisted choice, overriding the opposite
		// startup value and keeping unrelated update preferences and history.
		u.h.cfg.AutoUpdateNodes = new(!enabled)
		u = newUpdater(u.h)
		u.h.upd = u
		if got := u.nodesEnabled(); got != enabled {
			t.Fatalf("after reload: policy=%v want %v", got, enabled)
		}
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			w = nodePolicyRequest(t, u, method, `{"auto_notice_seen":false,"auto_update_nodes":null}`)
			var view map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusOK || view["auto_update_nodes"] != enabled {
				t.Fatalf("%s readback: %d %s", method, w.Code, w.Body)
			}
		}
		var saved updateSettings
		if _, err := st.Setting(context.Background(), updateSettingsKey, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.AutoUpdateNodes == nil || *saved.AutoUpdateNodes != enabled || saved.auto() != original.auto() ||
			!reflect.DeepEqual(saved.History, original.History) || !reflect.DeepEqual(saved.Bad, original.Bad) {
			t.Fatalf("persisted state changed unrelated settings: %+v", saved)
		}
		if got := u.h.devicesHello("m-one").AutoUpdateNodes; got != enabled {
			t.Fatalf("manager handshake policy=%v want %v", got, enabled)
		}
	}
}

// Only the unset default is on: an "off" in hub.json or in the update settings stays off, and is what the manager is told.
func TestNodeUpdatesStayOffWhereTheOwnerTurnedThemOff(t *testing.T) {
	for name, c := range map[string]struct {
		file    string
		saved   *bool
		enabled bool
	}{
		"unset":               {`{"token":"t"}`, nil, true},
		"off in hub.json":     {`{"token":"t","auto_update_nodes":false}`, nil, false},
		"on in hub.json":      {`{"token":"t","auto_update_nodes":true}`, nil, true},
		"off in the settings": {`{"token":"t","auto_update_nodes":true}`, new(false), false},
		"on in the settings":  {`{"token":"t","auto_update_nodes":false}`, new(true), true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "hub.json"), []byte(c.file), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := readConfigFile(dir)
			if err != nil {
				t.Fatal(err)
			}
			u, st, settings := updaterWithStoredSettings(t)
			u.h.cfg.AutoUpdateNodes = cfg.AutoUpdateNodes
			settings.AutoUpdateNodes = c.saved
			if err := st.PutSetting(context.Background(), updateSettingsKey, settings); err != nil {
				t.Fatal(err)
			}
			if got := u.nodesEnabledFor(true); got != c.enabled || u.nodesEnabled() != c.enabled {
				t.Fatalf("node updates %v (manager told %v), want %v", u.nodesEnabled(), got, c.enabled)
			}
		})
	}
}

func TestNodePolicySettingsFailuresStayDisabled(t *testing.T) {
	u, st, _ := updaterWithStoredSettings(t)
	st.readErr = errors.New("unavailable")
	u.h.cfg.AutoUpdateNodes = new(true)
	if u.nodesEnabled() {
		t.Fatal("unread persisted policy enabled deployment")
	}
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"auto_update_nodes":true}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("read failure: %d %s", w.Code, w.Body)
	}
	st.readErr = nil
	u.h.cfg.AutoUpdateNodes = new(false)
	st.writeErr = errors.New("unavailable")
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"auto_update_nodes":true}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("write failure: %d %s", w.Code, w.Body)
	}
	if u.nodesEnabled() || u.h.devicesConfig().AutoUpdateNodes {
		t.Fatal("failed save enabled deployment")
	}
	u.h.devices.mu.Lock()
	due := u.h.devices.due || u.h.devices.nodeUpdateDue
	u.h.devices.mu.Unlock()
	if due {
		t.Fatal("failed save scheduled a config broadcast or node update")
	}
	st.writeErr = nil
	for _, body := range []string{`{"auto_update_nodes":"true"}`, `{"auto_update_nodes":1}`} {
		if w := nodePolicyRequest(t, u, http.MethodPut, body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid policy: %d %s", w.Code, w.Body)
		}
	}
}

// Turning node updates on holds a switch behind the edge for nothing more: an Agent in a terminal survives both the
// switch and the node's update. The Agent of a temporary node, which may run in its process, still holds it.
func TestNodePolicyHoldsNoSwitchForAgentsNobodyCuts(t *testing.T) {
	p := newPublisher(t, "v2-202611021700", 202611021700)
	h, m, _, _ := updatingHub(t, p, "release")
	h.slot = &hubedge.Slot{}
	setSessions(m, proto.Session{SessionID: "work", Status: proto.StatusWorking, Host: proto.EngineHerdr})
	if w := nodePolicyRequest(t, h.upd, http.MethodPut, `{"auto_update_nodes":true}`); w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	if h.cfg.AutoUpdateNodes != nil || !h.upd.nodesEnabled() {
		t.Fatal("the persisted enable did not take")
	}
	if busy := h.updateBusy(); len(busy) != 0 {
		t.Fatalf("an Agent in a terminal held the switch: %+v", busy)
	}
	setSessions(m, proto.Session{SessionID: "direct", Status: proto.StatusWorking})
	if len(h.updateBusy()) != 1 {
		t.Fatal("the Agent of a temporary node was not protected")
	}
}

func TestNodePolicyPreservesManagedReleaseTrees(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			root, staged := t.TempDir(), t.TempDir()
			old := filepath.Join(root, "release-old")
			if err := os.Mkdir(old, 0o755); err != nil {
				t.Fatal(err)
			}
			name := "personad-linux-amd64"
			for _, suffix := range []string{"", ".version", ".prev", ".gz"} {
				if err := os.WriteFile(filepath.Join(old, name+suffix), []byte("immutable"+suffix), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, "nodes")
			if err := os.Symlink(old, link); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PERSONA_NODE_BINARIES", link)
			if err := os.WriteFile(filepath.Join(staged, name), []byte("new release"), 0o755); err != nil {
				t.Fatal(err)
			}
			h := newTestHub(t)
			h.cfg.AutoUpdateNodes = new(enabled)
			h.version = "new"
			h.upd.updateNodes(context.Background(), staged, "old")
			for _, suffix := range []string{"", ".version", ".prev", ".gz"} {
				got, err := os.ReadFile(filepath.Join(old, name+suffix))
				if err != nil || string(got) != "immutable"+suffix {
					t.Fatalf("release changed: %s %s %v", suffix, got, err)
				}
			}
			if got, err := os.Readlink(link); err != nil || got != old {
				t.Fatalf("pointer changed: %s %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(staged, name)); err != nil || string(got) != "new release" {
				t.Fatal("candidate changed", err)
			}
		})
	}
}
