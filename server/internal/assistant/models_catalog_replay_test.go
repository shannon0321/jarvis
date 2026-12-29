package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/applaunch"
	"github.com/shannon0321/jarvis/server/internal/node/catalogsrc"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type catalogReplayDevices struct{ *fleetDevs }

func (catalogReplayDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.CatalogRevisions
}

func TestPickerCatalogRevisionReplay(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	s.models.picker = modelcatalog.NewCache("", time.Now, t.Logf)
	nodeCache := modelcatalog.NewCache("", time.Now, t.Logf)
	devices := newFleetDevs()
	s.devs = catalogReplayDevices{devices}
	devices.add("server", "Server")
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-cli")
	if err := os.WriteFile(bin, []byte("executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	const declaration = `{"mock-cli":{"display_name":"Mock CLI","command":["mock-cli"],
		"protocol_family":"app_server","catalog":{"source":{"kind":"exec","argv":["models"]},"allow_typed_model":false}}}`
	if err := os.WriteFile(filepath.Join(dir, applaunch.Filename), []byte(declaration), 0o600); err != nil {
		t.Fatal(err)
	}
	registered, err := applaunch.Load(dir)
	if err != nil || len(registered) != 1 {
		t.Fatalf("load catalog declaration: %v %v", registered, err)
	}
	launcher := registered[0]
	spec, name, id := *launcher.Catalog, launcher.Name, "model-a"
	var reads int
	reader := catalogsrc.New(catalogsrc.Dependencies{Exec: func(context.Context, []string, []string) ([]byte, error) {
		reads++
		return json.Marshal([]proto.AgentModel{{ID: id}})
	}})
	var revisionDown bool
	f.answerNode(DeviceLaunchersList, func(_ string, raw json.RawMessage) (any, error) {
		var ask struct {
			CatalogRevisionOnly bool `json:"catalog_revision_only"`
		}
		if err := json.Unmarshal(raw, &ask); err != nil {
			return nil, err
		}
		if revisionDown && ask.CatalogRevisionOnly {
			return nil, errors.New("revision temporarily unavailable")
		}
		revision := catalogsrc.Fingerprint(spec, bin, "", "")
		return map[string]any{"launchers": applaunch.Merge(nil, registered),
			"catalog_revisions": map[string]string{name: revision}}, nil
	})
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		revision := catalogsrc.Fingerprint(spec, bin, "", "")
		var ask struct{ Refresh bool }
		if err := json.Unmarshal(raw, &ask); err != nil {
			return nil, err
		}
		return nodeCache.Read(t.Context(), name, revision, ask.Refresh, time.Second, func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
			out, err := reader.Read(ctx, spec, refresh)
			out.Agent, out.CatalogFingerprint = launcher.Agent(), revision
			return out, err
		})
	})
	read := func(want string) string {
		t.Helper()
		r := request(s, "GET", "/api/v1/machines/server/launchers/mock-cli/models", "")
		var got proto.LauncherModels
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || len(got.Models) != 1 ||
			got.Models[0].ID != want || got.AllowTypedModel == nil || *got.AllowTypedModel || got.CatalogFingerprint == "" {
			t.Fatalf("picker wants %s: %d %s", want, r.Code, r.Body)
		}
		return got.CatalogFingerprint
	}
	before := read(id)
	if read(id) != before || reads != 1 {
		t.Fatalf("unchanged catalog asked the source %d times", reads)
	}
	id = "model-b"
	at := time.Unix(200, 0)
	if err := os.Chtimes(bin, at, at); err != nil {
		t.Fatal(err)
	}
	revisionDown = true
	if got := read("model-a"); got != before || reads != 1 {
		t.Fatalf("revision failure discarded the saved catalog %q after %d source reads", got, reads)
	}
	revisionDown = false
	if after := read(id); after == before || reads != 2 {
		t.Fatalf("stale fingerprint %q after %d source reads", after, reads)
	}
}

func TestSelectionEntryPointsReplay(t *testing.T) {
	for _, tc := range []struct {
		name, model                               string
		closed, remembered, refreshed, bare, want bool
	}{
		{name: "listed", model: "listed", closed: true, want: true},
		{name: "newly listed", model: "new-model", closed: true, refreshed: true, want: true},
		{name: "closed", model: "missing", closed: true},
		{name: "remembered but closed", model: "missing", closed: true, remembered: true},
		{name: "explicit and open", model: "missing", want: true},
		{name: "remembered and open", model: "missing", bare: true, remembered: true, want: true},
		{name: "unqualified and open", model: "missing", bare: true},
		{name: "invalid", model: "invalid model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &a2aLaunchTestStore{Store: todoTestDB(t)}
			s, f := newQuietServiceOn(t, store)
			store.process = s.agents.ProcessMessage
			f.startReply = func(args map[string]any, row *proto.Session) {
				if id, ok := args["session_id"].(string); ok {
					row.SessionID = id
				}
			}
			setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude", Model: "listed"})
			f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude", Source: "path"}}
			f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Agent: "claude", Launcher: "claude",
				Assistant: true, Status: proto.StatusIdle})
			var refreshes atomic.Int32
			f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
				var ask struct{ Refresh bool }
				if err := json.Unmarshal(raw, &ask); err != nil {
					return nil, err
				}
				allow := !tc.closed
				out := proto.LauncherModels{Agent: "claude", AllowTypedModel: &allow, SupportsStartModel: true, Models: []proto.AgentModel{{ID: "listed", Default: true}}}
				if ask.Refresh {
					refreshes.Add(1)
					if tc.refreshed {
						out.Models = append(out.Models, proto.AgentModel{ID: tc.model})
					}
				}
				return out, nil
			})
			if tc.remembered {
				if err := s.putSetting(t.Context(), launchersCustomModelsKey, []customModel{{Machine: "server", Launcher: "claude", Model: tc.model}}); err != nil {
					t.Fatal(err)
				}
			}
			launcher, taskModel := "claude", "claude/"+tc.model
			peer := map[string]any{"cwd": "/code/replay", "model": tc.model, "prompt": "Read the source."}
			if tc.bare {
				launcher, taskModel = "", tc.model
			} else {
				peer["launcher"] = launcher
			}
			task := PlanTask{Title: "Inspect", Prompt: "Read the source.", Machine: "server", Cwd: "/code/replay", Model: taskModel}
			var wantRefreshes int32
			if tc.model != "listed" && !strings.Contains(tc.model, " ") {
				wantRefreshes = 1
			}
			result := s.mcpCall(t.Context(), "server", "conv1", "a2a_create", mustMarshalJSON(t, peer), true)
			if result.IsError == tc.want {
				t.Errorf("a2a_create: %s", resultText(result))
			}
			if got := refreshes.Swap(0); got != wantRefreshes {
				t.Errorf("a2a_create: got %d catalog reprobes, want %d", got, wantRefreshes)
			}
			_, err := s.startOn(t.Context(), "server", StartParams{Launcher: launcher, Model: tc.model, Cwd: "/code/replay", Text: "Inspect."}, false)
			if (err == nil) != tc.want {
				t.Errorf("start.go: %v", err)
			}
			if got := refreshes.Swap(0); got != wantRefreshes {
				t.Errorf("start.go: got %d catalog reprobes, want %d", got, wantRefreshes)
			}
			result, err = runResult(t, s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{wireTask(task)}})
			if (err == nil && !result.IsError) != tc.want {
				t.Errorf("task_plan: %s (%v)", resultText(result), err)
			}
			// Successful plans validate again when dispatch begins.
			if got := refreshes.Load(); got < wantRefreshes || got > 2*wantRefreshes {
				t.Errorf("task_plan: got %d catalog reprobes, want %d per validation", got, wantRefreshes)
			}
		})
	}
}

func TestSelectionReprobeSharesPickerFreshness(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	start := time.Unix(100, 0)
	var age atomic.Int64
	s.models.picker = modelcatalog.NewCache("", func() time.Time {
		return start.Add(time.Duration(age.Load()))
	}, t.Logf)
	var forced atomic.Int32
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var ask struct{ Refresh bool }
		if err := json.Unmarshal(raw, &ask); err != nil {
			return nil, err
		}
		if ask.Refresh {
			forced.Add(1)
		}
		return proto.LauncherModels{Agent: "claude", AllowTypedModel: new(false),
			Models: []proto.AgentModel{{ID: "available"}}}, nil
	})
	miss := func(model string, want int32) {
		t.Helper()
		_, err := s.validateSelection(t.Context(), "server", models.SelectionRequest{Launcher: "claude", Model: model})
		if err == nil || forced.Load() != want {
			t.Fatalf("selection of %q: %v, %d forced probes, want %d", model, err, forced.Load(), want)
		}
	}
	miss("unlisted", 0) // A cold read already obtained a fresh catalog.
	age.Store(int64(29 * time.Second))
	miss("another-unlisted", 0)
	age.Store(int64(30 * time.Second))
	miss("unlisted", 1)
	miss("another-unlisted", 1)
	r := request(s, "GET", "/api/v1/machines/server/launchers/claude/models?refresh=1", "")
	if r.Code != 200 || forced.Load() != 2 {
		t.Fatalf("manual refresh: %d %s, %d forced probes", r.Code, r.Body, forced.Load())
	}
}

func TestLegacyPickerInvalidatesOnNodeVersion(t *testing.T) {
	f := newFakeHub().withMachine()
	f.devices = []Device{{ID: "server", Online: true, Version: "1.0.0", ClaudeVersion: "2.0.0"}}
	s := newTestService(t, f)
	s.models.picker = modelcatalog.NewCache("", time.Now, t.Logf)
	model := "original"
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, _ json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: model}}}, nil
	})
	read := func(want string) {
		t.Helper()
		out, err := s.askLauncherModels(t.Context(), "server", "claude", false)
		if err != nil || len(out.Models) != 1 || out.Models[0].ID != want {
			t.Fatalf("legacy catalog: %+v, %v, want %q", out, err, want)
		}
	}
	read("original")
	model = "updated"
	f.mu.Lock()
	f.devices[0].ClaudeVersion = "2.1.0"
	f.mu.Unlock()
	read("original")
	f.mu.Lock()
	f.devices[0].Version = "1.1.0"
	f.mu.Unlock()
	read("updated")
}
