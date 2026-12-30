package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestDevelopmentAvailableWithBuiltInQuiesce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("development updates are unsupported on Windows")
	}
	h := newTestHub(t)
	u := h.upd
	// No hub.json development section: the hub pauses its own writers.
	h.cfg.Update.Development = nil
	if !u.developmentAvailable() {
		t.Fatal("built-in pause did not make development updates available")
	}
	v, _ := getUpdate(t, u)
	if !v.Development.Configured || v.Development.Why != "" {
		t.Fatalf("development view: %+v", v.Development)
	}
	// Hooks are an override and must be a pair.
	h.cfg.Update.Development = &update.DevelopmentConfig{Backup: update.DevelopmentBackupConfig{Quiesce: []string{"pause"}}}
	if u.developmentAvailable() {
		t.Fatal("a quiesce without resume was accepted")
	}
	if v, _ := getUpdate(t, u); v.Development.Configured || v.Development.Why == "" {
		t.Fatalf("half-configured override: %+v", v.Development)
	}
	h.cfg.Update.Development.Backup = update.DevelopmentBackupConfig{Quiesce: []string{"pause"}, Resume: []string{"resume"}}
	if !u.developmentAvailable() {
		t.Fatal("a complete hook pair was refused")
	}
	if v, _ := getUpdate(t, u); v.Development.BuiltinQuiesce {
		t.Fatal("external hooks still reported as the built-in pause")
	}
}

func TestDevelopmentBackupSettingsAreValidatedAndExposed(t *testing.T) {
	h := newTestHub(t)
	u := h.upd
	dir := filepath.Join(t.TempDir(), "snapshots")
	w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q,"development_backup_retain":5}`, dir))
	if w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	v, raw := getUpdate(t, u)
	if v.Development.BackupDirectory != dir || v.Development.BackupRetain != 5 || !v.Development.BuiltinQuiesce {
		t.Fatalf("settings not exposed: %+v", v.Development)
	}
	if v.Development.BackupDefaultDirectory != filepath.Join(h.cfg.dir, "update", "development-backups") {
		t.Fatalf("recommended directory = %q", v.Development.BackupDefaultDirectory)
	}
	if raw["development"].(map[string]any)["backup_retain"] != float64(5) {
		t.Fatal("retention missing from the JSON view")
	}
	// Empty restores the recommended folder.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_directory":""}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != v.Development.BackupDefaultDirectory {
		t.Fatalf("reset directory = %q", v.Development.BackupDirectory)
	}
	// An omitted field keeps the stored folder, including across a retention change.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_retain":4}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != v.Development.BackupDefaultDirectory || v.Development.BackupRetain != 4 {
		t.Fatalf("omitted folder changed it: %+v", v.Development)
	}
	// Collected data, relative paths and an out-of-range count are refused
	// without changing the stored settings.
	inside := filepath.Join(h.cfg.dir, "skills", "snapshots")
	for _, body := range []string{
		fmt.Sprintf(`{"development_backup_directory":%q}`, inside),
		`{"development_backup_directory":"relative/dir"}`,
		`{"development_backup_retain":51}`,
		`{"development_backup_retain":0}`,
		`{"development_backup_retain":-1}`,
	} {
		if w := nodePolicyRequest(t, u, http.MethodPut, body); w.Code != http.StatusConflict {
			t.Fatalf("%s -> %d: %s", body, w.Code, w.Body.String())
		}
	}
	if v, _ := getUpdate(t, u); v.Development.BackupRetain != 4 {
		t.Fatalf("refused request changed the retention: %+v", v.Development)
	}
}

// An explicit Web choice of the recommended folder wins over hub.json's
// directory, while an omitted field keeps hub.json's.
func TestDevelopmentRecommendedFolderOverridesHubConfig(t *testing.T) {
	h := newTestHub(t)
	u := h.upd
	custom := filepath.Join(t.TempDir(), "hub-config-snapshots")
	h.cfg.Update.Development = &update.DevelopmentConfig{Backup: update.DevelopmentBackupConfig{Directory: custom}}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != custom {
		t.Fatalf("hub.json directory = %q", v.Development.BackupDirectory)
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory == v.Development.BackupDefaultDirectory {
		t.Fatal("fixture has no hub.json directory")
	}
	// Omitting the field keeps hub.json's directory.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_retain":2}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != custom {
		t.Fatalf("omitted field lost hub.json's directory: %q", v.Development.BackupDirectory)
	}
	// "Use recommended" (an explicit empty value) selects the recommended one.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_directory":""}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	v, _ := getUpdate(t, u)
	if v.Development.BackupDirectory != v.Development.BackupDefaultDirectory {
		t.Fatalf("explicit recommended folder = %q, want %q", v.Development.BackupDirectory, v.Development.BackupDefaultDirectory)
	}
	u.mu.Lock()
	got := u.developmentBackupConfigLocked().Directory
	u.mu.Unlock()
	if got != v.Development.BackupDefaultDirectory {
		t.Fatalf("snapshot folder = %q, want %q", got, v.Development.BackupDefaultDirectory)
	}
}

// Snapshots that still need recovery keep the folder they are in: changing it
// would pause and dump writers again past the helper's fail-closed gates.
func TestDevelopmentFolderChangeRefusedWhileRecoveryPending(t *testing.T) {
	h := newTestHub(t)
	u := h.upd
	current := filepath.Join(t.TempDir(), "current")
	if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, current)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if err := os.WriteFile(filepath.Join(current, "coordination-pending.json"), []byte(`{"phase":"quiescing"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, other))
	if w.Code != http.StatusConflict {
		t.Fatalf("folder changed with a coordination marker: %d %s", w.Code, w.Body.String())
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != current {
		t.Fatalf("refused change moved the folder: %q", v.Development.BackupDirectory)
	}
	if err := os.Remove(filepath.Join(current, "coordination-pending.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(current, ".incomplete-fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, other)); w.Code != http.StatusConflict {
		t.Fatalf("folder changed with an incomplete snapshot: %d %s", w.Code, w.Body.String())
	}
	if err := os.RemoveAll(filepath.Join(current, ".incomplete-fixture")); err != nil {
		t.Fatal(err)
	}
	if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, other)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if v, _ := getUpdate(t, u); v.Development.BackupDirectory != other {
		t.Fatalf("folder after recovery = %q", v.Development.BackupDirectory)
	}
}

func TestDevelopmentBuiltInQuiescePausesWritesUntilResume(t *testing.T) {
	h := newTestHub(t)
	var ran bool
	gated := h.quiesceGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran = true }))
	serve := func(method string) int {
		ran = false
		w := httptest.NewRecorder()
		gated.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/example", nil))
		return w.Code
	}
	resume, err := h.upd.quiesceDevelopmentWriters(context.Background(), update.DevelopmentBackupConfig{Builtin: true})
	if err != nil {
		t.Fatal(err)
	}
	if code := serve(http.MethodPost); code != http.StatusServiceUnavailable || ran {
		t.Fatalf("write during pause: %d ran=%v", code, ran)
	}
	if code := serve(http.MethodGet); code != http.StatusOK || !ran {
		t.Fatalf("read during pause: %d ran=%v", code, ran)
	}
	resume()
	if code := serve(http.MethodPost); code != http.StatusOK || !ran {
		t.Fatalf("write after resume: %d ran=%v", code, ran)
	}
	// A second resume is harmless.
	resume()

	// hub.json hooks are the helper's to run: the hub stays open.
	resume, err = h.upd.quiesceDevelopmentWriters(context.Background(),
		update.DevelopmentBackupConfig{Quiesce: []string{"pause"}, Resume: []string{"resume"}})
	if err != nil {
		t.Fatal(err)
	}
	if code := serve(http.MethodPost); code != http.StatusOK || !ran {
		t.Fatalf("external hooks paused the hub: %d ran=%v", code, ran)
	}
	resume()

	// A half-configured override is never replaced by the built-in pause.
	if _, err := h.upd.quiesceDevelopmentWriters(context.Background(),
		update.DevelopmentBackupConfig{Quiesce: []string{"pause"}}); err == nil {
		t.Fatal("half-configured hooks paused the hub")
	}
	if code := serve(http.MethodPost); code != http.StatusOK {
		t.Fatal("refused quiesce left the hub paused")
	}
}

func TestDevelopmentPlatformsFollowRegisteredMachines(t *testing.T) {
	h := newTestHub(t)
	own := runtime.GOOS + "-" + runtime.GOARCH
	if got := h.upd.developmentPlatforms(); !slices.Equal(got, []string{own}) {
		t.Fatalf("Hub-only platforms: %v", got)
	}
	for _, c := range []struct {
		id, os, arch string
		offline      bool
		registered   bool
	}{
		{"mac", "darwin", "arm64", false, true},
		{"same-platform", "darwin", "arm64", false, true},
		{"offline", "linux", "arm64", true, true},
		{"never-seen", "", "", true, true},
		{"partial", "linux", "", true, true},
		{"other-hub", "windows", "amd64", false, false},
	} {
		mc := MachineConfig{ID: c.id, Kind: "ssh"}
		if c.registered {
			h.cfg.Machines = append(h.cfg.Machines, mc)
		}
		m := newMachine(h, mc)
		m.online = !c.offline
		if c.offline {
			m.snap = &proto.Machine{OS: c.os, Arch: c.arch}
		} else {
			m.info = proto.NodeInfo{OS: c.os, Arch: c.arch}
		}
		h.machines, h.byID[c.id] = append(h.machines, m), m
	}
	want := []string{own, "darwin-arm64", "linux-arm64"}
	slices.Sort(want)
	if got := h.upd.developmentPlatforms(); !slices.Equal(got, slices.Compact(want)) {
		t.Fatalf("platforms %v, want %v", got, want)
	}
}

func TestDevelopmentBackupIsNotAStoppedReleaseSource(t *testing.T) {
	p := newPublisher(t, "v0.1.17-177-g563f7fde5b-202611071005", 202611071005)
	h, _ := behindHub(t, p)
	u := h.upd
	if _, err := u.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !u.view().SourceBehind {
		t.Fatal("fixture does not exercise a stopped release source")
	}
	// A saved program version can predate the current release. Selecting it
	// under Web development says nothing about the health of the Git source.
	u.settings.Source = "web-dev"
	u.release.Development = &update.DevelopmentCandidate{Commit: strings.Repeat("b", 40), BackupID: "snapshot-fixture"}
	v, raw := getUpdate(t, u)
	if v.SourceBehind || raw["source_behind"] != nil {
		t.Fatal("historical backup reported as stopped update source")
	}
	if v.Latest == nil || v.Latest.Newer || v.Latest.BackupID != "snapshot-fixture" {
		t.Fatal("backup selection was lost")
	}
}

func TestDevelopmentRejectsUnrebuiltPackagesThatCannotBeSetAside(t *testing.T) {
	h := newTestHub(t)
	nodes := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	stale := filepath.Join(nodes, "personad-windows-amd64")
	if err := os.WriteFile(stale, []byte("old package"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stale+".prev", 0700); err != nil {
		t.Fatal(err)
	}
	if err := h.upd.updateNodes(context.Background(), t.TempDir(), "previous-version", &update.DevelopmentCandidate{}); err == nil {
		t.Fatal("accepted stale packages that still claim the new version")
	}
}

func TestDevelopmentSettingsOptInAndActiveChannelGuard(t *testing.T) {
	u, _, _ := updaterWithStoredSettings(t)
	u.h.cfg.Update.Development = &update.DevelopmentConfig{}
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"source":"web-dev"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if u.view().Auto || u.wantsAuto() {
		t.Fatal("inherited release automatic updates")
	}
	if v := u.view(); !v.Development.Configured || v.Development.Branch != "main" {
		t.Fatalf("unexpected development source: %+v", v.Development)
	}
	u.running = true
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"source":"release"}`); w.Code != 409 {
		t.Fatal("switched during an update")
	}
	u.running = false
	// The hub pauses its own writers, so no hub.json hook is needed.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"auto":true}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	// A half-configured override is refused, not silently replaced by the
	// built-in pause.
	u.h.cfg.Update.Development.Backup = update.DevelopmentBackupConfig{Quiesce: []string{"pause"}}
	if u.developmentAvailable() {
		t.Fatal("availability accepted a quiesce without resume")
	}
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"auto":true}`); w.Code != 409 {
		t.Fatal("enabled automatic updates with a half-configured override")
	}
	u.h.cfg.Update.Development.Backup = update.DevelopmentBackupConfig{Quiesce: []string{"pause"}, Resume: []string{"resume"}}
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"auto":true}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if !u.settings.DevelopmentAuto {
		t.Fatal("explicit automatic choice lost")
	}
	for _, source := range []string{"release", "web-dev"} {
		u.settings.DevelopmentBackup = &update.DevelopmentBackup{ID: "previous-channel"}
		if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"source":%q}`, source)); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		if u.settings.DevelopmentBackup != nil {
			t.Fatal("channel switch retained the previous backup receipt")
		}
	}
	if u.settings.DevelopmentAuto {
		t.Fatal("channel switch retained development opt-in")
	}
	fence := update.Pending{ToBuild: 202611130000, Development: &update.DevelopmentCandidate{Commit: strings.Repeat("b", 40)}}
	if err := update.BeginDevelopmentAdoption(u.dir, fence); err != nil {
		t.Fatal(err)
	}
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"source":"release"}`); w.Code != 409 {
		t.Fatal("changed source across unresolved effects")
	}
}

func TestDevelopmentRepeatedCheckDoesNotMutatePublishedCandidate(t *testing.T) {
	for _, active := range []bool{false, true} {
		t.Run(fmt.Sprint(active), func(t *testing.T) {
			h := newTestHub(t)
			u := h.upd
			h.cfg.Update.Development = &update.DevelopmentConfig{Backup: update.DevelopmentBackupConfig{Quiesce: []string{"pause"}, Resume: []string{"resume"}}}
			candidate := &update.DevelopmentCandidate{Branch: "main", Commit: strings.Repeat("b", 40)}
			published := &update.Published{Manifest: &update.Manifest{Version: "frozen", Build: 202611130001}, Development: candidate}
			u.release, u.running = published, active
			u.settings.History = []updateRecord{{Source: "web-dev", Commit: candidate.Commit, Result: "rolled_back", ToBuild: 202611120001, ToVersion: "previous-attempt"}}
			u.devRun = func(_ context.Context, _ *update.DevelopmentConfig, _, _ string, _ map[string]any, result any) error {
				*result.(*update.DevelopmentCandidate) = *candidate
				return nil
			}
			r, err := u.checkDevelopment(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if published.Manifest.Version != "frozen" || published.Manifest.Build != 202611130001 {
				t.Fatal("check rewrote the published/installing manifest")
			}
			if r.Manifest.Version != "previous-attempt" {
				t.Fatal("rollback attempt identity was lost")
			}
			if active && u.release != published {
				t.Fatal("active candidate was replaced")
			}
		})
	}
}

func TestDevelopmentHeldHistorySkipsUnbuiltBadAndUnresolvedCandidates(t *testing.T) {
	for _, scenario := range []string{"unbuilt", "known-bad", "unresolved", "held"} {
		t.Run(scenario, func(t *testing.T) {
			h := newTestHub(t)
			u := h.upd
			u.loaded, u.settings.Source, u.settings.DevelopmentAuto = true, "web-dev", true
			h.build.Commit = strings.Repeat("a", 40)
			commit := strings.Repeat("b", 40)
			ancestors, _ := update.EncodeAncestors([]string{commit})
			u.release = &update.Published{Manifest: &update.Manifest{Version: "candidate", Build: 202611130001, Ancestors: ancestors}, Development: &update.DevelopmentCandidate{Commit: commit}}
			switch scenario {
			case "unbuilt":
				u.release.Manifest.Ancestors = ""
			case "known-bad":
				u.settings.DevelopmentBad = []string{commit}
			case "unresolved":
				if err := update.BeginDevelopmentAdoption(u.dir, update.Pending{ToBuild: 202611130001, Development: u.release.Development}); err != nil {
					t.Fatal(err)
				}
			}
			u.noteHeld(context.Background())
			if scenario == "held" {
				if len(u.settings.History) != 1 || u.settings.History[0].Source != "web-dev" || u.settings.History[0].Commit != commit {
					t.Fatal("missing attributed hold", u.settings.History)
				}
			} else if len(u.settings.History) != 0 {
				t.Fatal("false held reason", u.settings.History)
			}
		})
	}
}

func TestDevelopmentBackupKeepsUnstagedPackageIdentity(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(fmt.Sprint(broken), func(t *testing.T) {
			h := newTestHub(t)
			h.version = "saved-hub-version"
			dir, staged := t.TempDir(), t.TempDir()
			t.Setenv("PERSONA_NODE_BINARIES", dir)
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(dir, "personad-linux-arm64"), "retained unlabelled")
			write(filepath.Join(dir, "personad-windows-amd64"), "retained labelled")
			write(filepath.Join(dir, "personad-windows-amd64.version"), "explicit-old-version\n")
			write(filepath.Join(staged, "personad-linux-amd64"), "saved package")
			if broken {
				write(filepath.Join(dir, "personad-linux-arm64.version"), "")
			}
			err := h.upd.updateNodes(context.Background(), staged, "before-rollback", &update.DevelopmentCandidate{BackupID: "snapshot-fixture"})
			if broken {
				if err == nil {
					t.Fatal("accepted an unknown retained version")
				}
				if _, err := os.Stat(filepath.Join(staged, "personad-linux-amd64")); err != nil {
					t.Fatal("lost staging", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{
				"personad-linux-arm64":           "retained unlabelled",
				"personad-linux-arm64.version":   "before-rollback\n",
				"personad-windows-amd64":         "retained labelled",
				"personad-windows-amd64.version": "explicit-old-version\n",
				"personad-linux-amd64":           "saved package",
			} {
				if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
					t.Fatal(name, string(got), err)
				}
			}
		})
	}
}

// Finding #3: built-in quiesce mode refuses extra_databases, extra_roots, and
// other local managers (even owning no machines) when no external quiesce/resume
// hook pair is configured, and explains why in availability/reporting.
func TestDevelopmentRequiresExternalHooksForExtrasAndOtherLocalManagers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("development updates are unsupported on Windows")
	}
	hooks := update.DevelopmentBackupConfig{Quiesce: []string{"pause"}, Resume: []string{"resume"}}

	t.Run("extra_databases", func(t *testing.T) {
		h := newTestHub(t)
		u := h.upd
		h.cfg.Update.Development = &update.DevelopmentConfig{
			Backup: update.DevelopmentBackupConfig{ExtraDatabases: []string{"postgres://localhost/extra"}},
		}
		if u.developmentAvailable() {
			t.Fatal("built-in mode accepted extra_databases without external hooks")
		}
		v := u.viewIn(i18n.En)
		if v.Development.Configured || v.Development.BuiltinQuiesce || !strings.Contains(v.Development.Why, "extra databases") {
			t.Fatalf("development view did not explain extra_databases requirement: %+v", v.Development)
		}
		if _, err := u.quiesceDevelopmentWriters(context.Background(), h.cfg.Update.Development.Backup); err == nil {
			t.Fatal("quiesceDevelopmentWriters accepted extra_databases without hooks")
		}
		withHooks := hooks
		withHooks.ExtraDatabases = []string{"postgres://localhost/extra"}
		h.cfg.Update.Development.Backup = withHooks
		if !u.developmentAvailable() {
			t.Fatal("extra_databases with external hooks was refused")
		}
		if v, _ := getUpdate(t, u); !v.Development.Configured || v.Development.BuiltinQuiesce {
			t.Fatalf("unexpected development view with hooks: %+v", v.Development)
		}
	})

	t.Run("extra_roots", func(t *testing.T) {
		h := newTestHub(t)
		u := h.upd
		h.cfg.Update.Development = &update.DevelopmentConfig{
			Backup: update.DevelopmentBackupConfig{ExtraRoots: []string{"/srv/extra"}},
		}
		if u.developmentAvailable() {
			t.Fatal("built-in mode accepted extra_roots without external hooks")
		}
		v := u.viewIn(i18n.En)
		if v.Development.Configured || v.Development.BuiltinQuiesce || !strings.Contains(v.Development.Why, "extra roots") {
			t.Fatalf("development view did not explain extra_roots requirement: %+v", v.Development)
		}
		withHooks := hooks
		withHooks.ExtraRoots = []string{"/srv/extra"}
		h.cfg.Update.Development.Backup = withHooks
		if !u.developmentAvailable() {
			t.Fatal("extra_roots with external hooks was refused")
		}
	})

	t.Run("other local manager with no owned machines", func(t *testing.T) {
		h := newTestHub(t)
		u := h.upd
		// Built-in assistant manager.json alone still permits built-in quiesce.
		asstDir := filepath.Join(h.cfg.dir, "managers", "assistant")
		if err := os.MkdirAll(asstDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(asstDir, "manager.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		// Stray regular files (e.g. .DS_Store or README) and symlinks to files
		// under managers/ must not be mistaken for another local manager.
		if err := os.WriteFile(filepath.Join(h.cfg.dir, "managers", ".DS_Store"), []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(h.cfg.dir, "managers", "README.txt"), []byte("note"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(h.cfg.dir, "managers", "README.txt"), filepath.Join(h.cfg.dir, "managers", "readme-link")); err != nil {
			t.Fatal(err)
		}
		if !u.developmentAvailable() {
			t.Fatal("built-in assistant manager.json or stray files under managers/ blocked built-in quiesce")
		}

		// Adding another local manager with no owned machines refuses built-in mode.
		otherDir := filepath.Join(h.cfg.dir, "managers", "m-other")
		if err := os.MkdirAll(otherDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, "manager.json"), []byte(`{"database_url":"postgres://localhost/other"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if u.developmentAvailable() {
			t.Fatal("built-in mode accepted another local manager without external hooks")
		}
		v := u.viewIn(i18n.En)
		if v.Development.Configured || v.Development.BuiltinQuiesce || !strings.Contains(v.Development.Why, "local manager") {
			t.Fatalf("development view did not explain local manager requirement: %+v", v.Development)
		}
		if _, err := u.quiesceDevelopmentWriters(context.Background(), update.DevelopmentBackupConfig{Builtin: true}); err == nil {
			t.Fatal("quiesceDevelopmentWriters accepted another local manager in built-in mode")
		}
		// Configuring external hooks restores availability.
		h.cfg.Update.Development = &update.DevelopmentConfig{Backup: hooks}
		if !u.developmentAvailable() {
			t.Fatal("another local manager with external hooks was refused")
		}
		if v, _ := getUpdate(t, u); !v.Development.Configured || v.Development.BuiltinQuiesce {
			t.Fatalf("unexpected development view with hooks: %+v", v.Development)
		}
	})
}

// Finding #6: changing development_backup_directory or development_backup_retain
// is refused with err_busy while an update or check is active, or if the
// effective folder changed before u.mu was re-acquired.
func TestDevelopmentBackupSettingsRefusedWhileActiveOrFolderChanged(t *testing.T) {
	t.Run("active update or check", func(t *testing.T) {
		for _, mode := range []string{"running", "checking", "unconfirmed"} {
			t.Run(mode, func(t *testing.T) {
				h := newTestHub(t)
				u := h.upd
				switch mode {
				case "running":
					u.running = true
				case "checking":
					u.checking = true
				case "unconfirmed":
					u.confirmed = false
				}
				candidate := filepath.Join(t.TempDir(), "should-not-be-created")
				if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, candidate)); w.Code != http.StatusConflict {
					t.Fatalf("folder change during %s -> %d: %s", mode, w.Code, w.Body.String())
				}
				if _, err := os.Lstat(candidate); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("refused folder change during %s created directory: %v", mode, err)
				}
				if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_retain":9}`); w.Code != http.StatusConflict {
					t.Fatalf("retain change during %s -> %d: %s", mode, w.Code, w.Body.String())
				}
				if v, _ := getUpdate(t, u); v.Development.BackupRetain != developmentBackupRetainDefault {
					t.Fatalf("retain changed during %s: %d", mode, v.Development.BackupRetain)
				}
			})
		}
	})

	t.Run("effective folder changed before save re-acquires lock", func(t *testing.T) {
		for _, race := range []string{"folder-changed", "update-started"} {
			t.Run(race, func(t *testing.T) {
				u, _, _ := updaterWithStoredSettings(t)
				initial := filepath.Join(t.TempDir(), "initial")
				next := filepath.Join(t.TempDir(), "next")
				other := filepath.Join(t.TempDir(), "other")
				u.mu.Lock()
				u.settings.DevelopmentBackupDirectory = &initial
				u.loaded = true
				u.mu.Unlock()
				u.testAfterBackupRecoveryCheck = func() {
					u.mu.Lock()
					if race == "folder-changed" {
						u.settings.DevelopmentBackupDirectory = &other
					} else {
						u.running = true
					}
					u.mu.Unlock()
				}
				if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, next)); w.Code != http.StatusConflict {
					t.Fatalf("race %s was not refused -> %d: %s", race, w.Code, w.Body.String())
				}
				u.mu.Lock()
				got := ""
				if u.settings.DevelopmentBackupDirectory != nil {
					got = *u.settings.DevelopmentBackupDirectory
				}
				u.mu.Unlock()
				want := initial
				if race == "folder-changed" {
					want = other
				}
				if got != want {
					t.Fatalf("saved directory after %s = %q, want %q", race, got, want)
				}
			})
		}
	})

	t.Run("combined source and folder change keeps settings intact on race refusal", func(t *testing.T) {
		for _, race := range []string{"folder-changed", "update-started"} {
			t.Run(race, func(t *testing.T) {
				u, _, _ := updaterWithStoredSettings(t)
				initial := filepath.Join(t.TempDir(), "initial")
				next := filepath.Join(t.TempDir(), "next")
				other := filepath.Join(t.TempDir(), "other")
				receipt := &update.DevelopmentBackup{ID: "keep-receipt"}
				u.mu.Lock()
				u.settings.Source = "web-dev"
				u.settings.DevelopmentAuto = true
				u.settings.DevelopmentBackup = receipt
				u.settings.DevelopmentBackupDirectory = &initial
				u.loaded = true
				u.mu.Unlock()
				u.testAfterBackupRecoveryCheck = func() {
					u.mu.Lock()
					if race == "folder-changed" {
						u.settings.DevelopmentBackupDirectory = &other
					} else {
						u.running = true
					}
					u.mu.Unlock()
				}
				body := fmt.Sprintf(`{"source":"release","development_backup_directory":%q}`, next)
				if w := nodePolicyRequest(t, u, http.MethodPut, body); w.Code != http.StatusConflict {
					t.Fatalf("combined race %s was not refused -> %d: %s", race, w.Code, w.Body.String())
				}
				u.mu.Lock()
				gotSource := u.settings.Source
				gotDevAuto := u.settings.DevelopmentAuto
				gotBackup := u.settings.DevelopmentBackup
				gotDir := ""
				if u.settings.DevelopmentBackupDirectory != nil {
					gotDir = *u.settings.DevelopmentBackupDirectory
				}
				u.mu.Unlock()
				wantDir := initial
				if race == "folder-changed" {
					wantDir = other
				}
				if gotSource != "web-dev" || !gotDevAuto || gotBackup == nil || gotBackup.ID != "keep-receipt" || gotDir != wantDir {
					t.Fatalf("rejected combined request mutated settings after %s: source=%q devAuto=%v backup=%+v dir=%q (want dir %q)",
						race, gotSource, gotDevAuto, gotBackup, gotDir, wantDir)
				}
			})
		}
	})

	t.Run("ABA update failure or late recovery marker before save re-acquires lock", func(t *testing.T) {
		for _, race := range []string{"update-failed-with-incomplete-marker", "incomplete-marker-without-active-flag", "update-ran-and-finished"} {
			t.Run(race, func(t *testing.T) {
				u, _, _ := updaterWithStoredSettings(t)
				initial := filepath.Join(t.TempDir(), "initial")
				if err := os.Mkdir(initial, 0o700); err != nil {
					t.Fatal(err)
				}
				next := filepath.Join(t.TempDir(), "next")
				u.mu.Lock()
				u.settings.DevelopmentBackupDirectory = &initial
				u.loaded = true
				u.mu.Unlock()
				u.testAfterBackupRecoveryCheck = func() {
					switch race {
					case "update-failed-with-incomplete-marker":
						u.mu.Lock()
						u.running = true
						u.opGen++
						u.mu.Unlock()
						if err := os.Mkdir(filepath.Join(initial, ".incomplete-aba"), 0o700); err != nil {
							t.Fatal(err)
						}
						u.mu.Lock()
						u.running = false
						u.checking = false
						u.mu.Unlock()
					case "incomplete-marker-without-active-flag":
						if err := os.Mkdir(filepath.Join(initial, ".incomplete-late"), 0o700); err != nil {
							t.Fatal(err)
						}
					case "update-ran-and-finished":
						u.mu.Lock()
						u.running = true
						u.opGen++
						u.running = false
						u.checking = false
						u.mu.Unlock()
					}
				}
				w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, next))
				if w.Code != http.StatusConflict {
					t.Fatalf("ABA race %s was not refused -> %d: %s", race, w.Code, w.Body.String())
				}
				if race != "update-ran-and-finished" && !strings.Contains(w.Body.String(), "incomplete") {
					t.Fatalf("ABA race %s body = %s, want incomplete recovery refusal", race, w.Body.String())
				}
				u.mu.Lock()
				got := ""
				if u.settings.DevelopmentBackupDirectory != nil {
					got = *u.settings.DevelopmentBackupDirectory
				}
				u.mu.Unlock()
				if got != initial {
					t.Fatalf("saved directory after %s = %q, want %q", race, got, initial)
				}
			})
		}
	})
}

// Finding #8b: backup_default_directory is canonicalized through symlinks and
// backup_directory_is_default stays true even when hub.json or cfg.dir uses a
// symlinked path.
func TestDevelopmentRecommendedDirectoryMatchesThroughSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	realHome := filepath.Join(t.TempDir(), "real-home")
	if err := os.MkdirAll(realHome, 0o700); err != nil {
		t.Fatal(err)
	}
	linkHome := filepath.Join(t.TempDir(), "link-home")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	h := newTestHub(t)
	h.cfg.dir = linkHome
	u := h.upd

	resolvedHome, err := filepath.EvalSymlinks(realHome)
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := filepath.Join(resolvedHome, "update", "development-backups")

	v, _ := getUpdate(t, u)
	if v.Development.BackupDefaultDirectory != wantDefault {
		t.Fatalf("BackupDefaultDirectory = %q, want %q", v.Development.BackupDefaultDirectory, wantDefault)
	}
	if !v.Development.BackupDirectoryIsDefault {
		t.Fatalf("expected BackupDirectoryIsDefault=true initially: %+v", v.Development)
	}

	// "Use recommended" stores the resolved path and keeps BackupDirectoryIsDefault true.
	if w := nodePolicyRequest(t, u, http.MethodPut, `{"development_backup_directory":""}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	v, _ = getUpdate(t, u)
	if v.Development.BackupDirectory != wantDefault || !v.Development.BackupDirectoryIsDefault {
		t.Fatalf("after Use recommended: %+v", v.Development)
	}

	// Custom directory flips BackupDirectoryIsDefault to false.
	custom := filepath.Join(t.TempDir(), "custom-snapshots")
	if w := nodePolicyRequest(t, u, http.MethodPut, fmt.Sprintf(`{"development_backup_directory":%q}`, custom)); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	v, _ = getUpdate(t, u)
	if v.Development.BackupDirectoryIsDefault {
		t.Fatalf("custom folder reported as default: %+v", v.Development)
	}

	// hub.json pointing to the unresolved symlinked recommended path still
	// reports BackupDirectoryIsDefault=true when Web override is unset.
	u.mu.Lock()
	u.settings.DevelopmentBackupDirectory = nil
	u.mu.Unlock()
	h.cfg.Update.Development = &update.DevelopmentConfig{
		Backup: update.DevelopmentBackupConfig{Directory: filepath.Join(linkHome, "update", "development-backups")},
	}
	v, _ = getUpdate(t, u)
	if !v.Development.BackupDirectoryIsDefault {
		t.Fatalf("symlinked hub.json recommended path reported as non-default: %+v", v.Development)
	}
}

func TestSourceOutcomeSurvivesReplacementAndBlocksAutomaticRetry(t *testing.T) {
	h := newTestHub(t)
	dir := filepath.Join(h.cfg.dir, "releases", "hub")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(record string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "source-state.json"), []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"pending":{"phase":"verifying","candidate":{"commit":"next"}}}`)
	if h.upd.sourceSettled(t.Context()) || h.upd.view().Confirmed {
		t.Fatal("candidate confirmed before the executor")
	}
	write(`{"pending":{"phase":"rollback_blocked"},"outcome":{"epoch":3,"source":"web-dev","commit":"next","auto":true,"result":"failed"}}`)
	if h.upd.sourceSettled(t.Context()) || h.upd.view().Confirmed || !slices.Contains(h.upd.settings.DevelopmentBad, "next") {
		t.Fatal("blocked handover was confirmed or lost its exclusion")
	}
	write(`{"active":{"commit":"before"},"outcome":{"epoch":3,"source":"web-dev","commit":"next","auto":true,"result":"rolled_back"}}`)
	if !h.upd.sourceSettled(t.Context()) || !h.upd.sourceSettled(t.Context()) || len(h.upd.settings.History) != 1 {
		t.Fatal("replayed handover produced duplicate history")
	}
}

func TestReleaseTransferRejectsPendingAndRestoresOwnershipOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source-state.json")
	for _, state := range []string{`{"pending":{"phase":"verifying"}}`, `{"active":{"commit":"old"}}`} {
		if err := os.WriteFile(path, []byte(state), 0600); err != nil {
			t.Fatal(err)
		}
		prior, err := sourcePreimage(dir)
		if strings.Contains(state, "pending") {
			if !errors.Is(err, errUpdateBusy) {
				t.Fatalf("pending accepted: %v", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			p := update.Pending{SourceReceipt: prior, ToBuild: 2, RecoveryReady: true}
			if err := update.Save(update.PendingPath(dir), p); err != nil {
				t.Fatal(err)
			}
			if err := p.DetachSource(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("stale ownership visible")
			}
			if _, restored, err := restoreUpdateIn(dir, 2, nil); err != nil || !restored {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != state {
			t.Fatal("lost source state")
		}
	}
}

func TestSourceRecoveryAfterObserverDeadline(t *testing.T) {
	h := newTestHub(t)
	file := filepath.Join(h.cfg.dir, "releases/hub/source-state.json")
	if err := update.Save(file, map[string]any{"pending": map[string]string{"phase": "rollback_blocked"}}); err != nil {
		t.Fatal(err)
	}
	h.upd.confirmed = false
	h.upd.sourceExpired.Store(true)
	if h.upd.isConfirmed() {
		t.Fatal("blocked source transaction was confirmed")
	}
	if err := update.Save(file, map[string]any{"active": map[string]string{"commit": "restored"}}); err != nil {
		t.Fatal(err)
	}
	if !h.upd.isConfirmed() || !h.upd.view().Confirmed {
		t.Fatal("same slot never observed completed recovery")
	}
}

func TestSourceBusyDefersWithoutExcludingAutoCandidate(t *testing.T) {
	h := newTestHub(t)
	u := h.upd
	commit := strings.Repeat("a", 40)
	h.build.Commit = commit
	m := newMachine(h, MachineConfig{ID: "busy", Name: "busy"})
	h.machines = []*Machine{m}
	setSessions(m, proto.Session{SessionID: "working", Status: proto.StatusWorking})
	u.settings.Source = "web-dev"
	u.settings.DevelopmentAuto = true
	u.running = true
	u.devRun = func(_ context.Context, _ *update.DevelopmentConfig, _, op string, _ map[string]any, out any) error {
		if op != "source_checkout" {
			t.Fatalf("unexpected operation %s", op)
		}
		out.(*struct{ Ancestors []string }).Ancestors = []string{commit}
		return nil
	}
	u.installCandidate(t.Context(), true, &update.Published{Manifest: &update.Manifest{Commit: commit, Build: 2, Version: "candidate"}, Development: &update.DevelopmentCandidate{Commit: commit}})
	if u.running || u.state != "available" || len(u.settings.DevelopmentBad) > 0 || len(u.settings.History) > 0 {
		t.Fatalf("busy candidate became failed: %+v", u.settings.History)
	}
}
