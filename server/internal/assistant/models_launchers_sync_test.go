package assistant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSettingsKeepLaunchersAcrossDeviceHandoff(t *testing.T) {
	s, f, store := modelService(t)
	f.hello.Locale = "en"
	f.hello.Assistant.Machines = []string{"server"}
	f.devicesFull = true
	f.launcherList = []proto.Launcher{{Name: "claude"}, {Name: "codex", Agent: "codex", Source: "zshrc"},
		{Name: "one"}, {Name: "two"}, {Name: "three"}, {Name: "four"}, {Name: "five"}}
	putLaunchers(t, s, storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "managed-a"}},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "managed-b"}})
	putTierProfiles(t, s, "economy", nil, nil)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.codex"})
	s.zshrcLaunchers(t.Context(), true)

	schedule := func(s *Service) ModelPurpose {
		t.Helper()
		text, failed := settingsCall(t, s, `{"action":"get","key":"models.schedule"}`)
		var p ModelPurpose
		if failed || json.Unmarshal([]byte(text), &p) != nil {
			t.Fatalf("schedule: %s", text)
		}
		return p
	}
	before := schedule(s)
	if len(before.ProviderIDs) != 9 || before.Effective.Provider != "launcher.codex" || !slices.Contains(before.ProviderIDs, before.Effective.Provider) || before.Status != modelUnverified {
		t.Fatalf("connected: %+v", before)
	}
	check := func(phase string, s *Service) {
		t.Helper()
		got := schedule(s)
		t.Logf("%s: %d providers, status %q", phase, len(got.ProviderIDs), got.Status)
		if !slices.Equal(got.ProviderIDs, before.ProviderIDs) || got.Status != before.Status || got.Effective != before.Effective {
			t.Errorf("%s: providers %v, effective %+v, status %q", phase, got.ProviderIDs, got.Effective, got.Status)
		}
		if seen, _ := s.zshrcLaunchersLastSeen(t.Context()); len(seen) != 1 || seen[0].Sync.State != "offline" || seen[0].Sync.SyncedAt == nil {
			t.Errorf("%s: missing last sync or stale marker: %+v", phase, seen)
		}
	}

	// A resident Manager still serves tools while its Hub connection is down.
	s.hub = unavailableRoomDevices{f, io.ErrClosedPipe}
	check("disconnected", s)

	// The successor has the scoped hello and the Manager store before the first device report.
	f.mu.Lock()
	f.devices, f.devicesFull = []Device{}, false
	f.mu.Unlock()
	next := newServiceOn(t, f, store)
	check("restored", next)
	text, failed := settingsCall(t, next, `{"action":"set","key":"model_profiles.tiers","value":{"tier":"review","launcher":"codex","effort":"high"}}`)
	if failed {
		t.Errorf("tier edit: %s", text)
	} else {
		profiles, _ := storedTiers(t, next)
		if tier, _ := tierOf(profiles, "economy", "review"); tier.Launcher != "codex" || tier.Effort != "high" {
			t.Errorf("saved tier: %+v", tier)
		}
	}
	if err := next.tierLauncherCheck(t.Context(), "unknown"); err == nil {
		t.Error("an unknown launcher passed validation")
	}
	f.mu.Lock()
	f.hello.Assistant.Machines = nil
	f.mu.Unlock()
	if err := next.tierLauncherCheck(t.Context(), "codex"); err == nil {
		t.Error("a stored ID outside the Manager's scope supplied a launcher")
	}
	f.mu.Lock()
	f.hello.Assistant.Machines, f.devicesOther = []string{"server"}, []string{"server"}
	f.mu.Unlock()
	if err := next.tierLauncherCheck(t.Context(), "codex"); err == nil {
		t.Error("an excluded machine supplied a launcher")
	}
	f.mu.Lock()
	f.devicesOther, f.devicesFull = nil, true
	f.mu.Unlock()
	if err := next.tierLauncherCheck(t.Context(), "codex"); err == nil {
		t.Error("a complete roster was overridden by an older hello")
	}
	f.mu.Lock()
	f.devices, f.launcherList = nil, []proto.Launcher{}
	f.mu.Unlock()
	next.zshrcLaunchers(t.Context(), true)
	if err := next.tierLauncherCheck(t.Context(), "codex"); err == nil {
		t.Error("an explicit empty node inventory did not retire the launcher")
	}
}

func TestLauncherExclusionSurvivesHandoff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool
		others   []string
	}{
		{"absorbed", false, []string{"alias"}},
		{"removed", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f, store := modelService(t)
			f.hello.Assistant.Machines = []string{"server", "alias"}
			f.sessions["alias"] = nil
			f.devices = []Device{{ID: "server", Online: true}, {ID: "alias", Online: true}}
			f.zshrc = map[string][]proto.Launcher{"server": {{Name: "valid"}}, "alias": {{Name: "stale"}}}
			s.zshrcLaunchers(ctx, true)
			if err := s.tierLauncherCheck(ctx, "stale"); err != nil {
				t.Fatalf("before exclusion: %v", err)
			}

			// An absorbed ID still routes through hello, but the inventory excludes it.
			f.devices = []Device{{ID: "server"}}
			f.devicesFull, f.devicesOther = tc.complete, tc.others
			checkOfflineLauncherScope(t, "excluded", s)
			s.hub = unavailableRoomDevices{f, io.ErrClosedPipe}
			checkOfflineLauncherScope(t, "disconnected", s)
			f.devices, f.devicesFull, f.devicesOther = []Device{}, false, nil
			next := newServiceOn(t, f, store)
			checkOfflineLauncherScope(t, "restored", next)

			// Only a later positive report restores the offline machine's eligibility.
			f.devices = []Device{{ID: "server"}, {ID: "alias"}}
			if err := next.tierLauncherCheck(ctx, "stale"); err != nil {
				t.Fatalf("reported again: %v", err)
			}
			f.devices = []Device{}
			if err := newServiceOn(t, f, store).tierLauncherCheck(ctx, "stale"); err != nil {
				t.Fatalf("restored after positive report: %v", err)
			}
		})
	}
}

func TestLauncherScanCannotUndoAnInventoryExclusion(t *testing.T) {
	s, f, store := modelService(t)
	f.hello.Assistant.Machines = []string{"server"}
	f.launcherList = []proto.Launcher{{Name: "stale"}}
	s.zshrcLaunchers(t.Context(), true)
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		f.launcherGate = gate
		done := make(chan []zshrcLaunchers, 1)
		go func() { done <- s.zshrcLaunchers(t.Context(), true, "server") }()
		synctest.Wait()
		f.devices, f.devicesOther = []Device{}, []string{"server"}
		s.zshrcLaunchersLastSeen(t.Context())
		close(gate)
		if rows := <-done; len(rows) != 0 {
			t.Errorf("late scan supplied excluded launchers: %+v", rows)
		}
	})
	f.devicesOther = nil
	next := newServiceOn(t, f, store)
	if err := next.tierLauncherCheck(t.Context(), "stale"); err == nil {
		t.Error("late scan cleared the persisted exclusion")
	}
}

func TestFirstLauncherScanHonorsInventoryExclusion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool
		others   []string
	}{
		{"absorbed", false, []string{"alias"}},
		{"complete absence", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, store := modelService(t)
			f.hello.Assistant.Machines = []string{"server", "alias"}
			f.sessions["alias"] = nil
			f.devices = []Device{{ID: "server", Online: true}, {ID: "alias", Online: true}}
			f.zshrc = map[string][]proto.Launcher{"server": {{Name: "valid"}}, "alias": {{Name: "stale"}}}
			var first []zshrcLaunchers
			synctest.Test(t, func(t *testing.T) {
				gate := make(chan struct{})
				f.launcherGate = gate
				done := make(chan []zshrcLaunchers, 1)
				go func() { done <- s.zshrcLaunchers(t.Context(), true) }()
				synctest.Wait()
				f.devices = []Device{{ID: "server"}}
				f.devicesFull, f.devicesOther = tc.complete, tc.others
				s.zshrcLaunchersLastSeen(t.Context())
				f.launcherGate = nil
				close(gate)
				first = <-done
			})
			if len(first) != 1 || first[0].MachineID != "server" {
				t.Errorf("first scan returned %d machines, want only server", len(first))
			}
			ctx := t.Context()
			var saved map[string]launcherList
			if ok, err := store.Setting(ctx, launchersZshrcKey, &saved); err != nil || !ok || len(saved) != 1 || len(saved["server"]) != 1 {
				t.Errorf("persisted machines=%d, want only server, err=%v", len(saved), err)
			}
			f.devices, f.devicesFull, f.devicesOther = []Device{}, false, nil
			next := newServiceOn(t, f, store)
			checkOfflineLauncherScope(t, "memory", s)
			checkOfflineLauncherScope(t, "restored", next)
			f.devices = []Device{{ID: "alias", Online: true}}
			f.zshrc["alias"] = []proto.Launcher{{Name: "fresh"}}
			next.zshrcLaunchers(ctx, true, "alias")
			f.devices = []Device{}
			if err := newServiceOn(t, f, store).tierLauncherCheck(ctx, "fresh"); err != nil {
				t.Fatalf("positive re-entry: %v", err)
			}
		})
	}
}

func TestLauncherExclusionRetriesFailedWrite(t *testing.T) {
	ctx := t.Context()
	s, f, store := modelService(t)
	f.hello.Assistant.Machines = []string{"server", "alias"}
	f.sessions["alias"] = nil
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "valid"}}, "alias": {{Name: "stale"}}}
	s.zshrcLaunchers(ctx, true)
	f.devices, f.devicesOther = []Device{{ID: "server"}}, []string{"alias"}
	store.setFailPut(io.ErrClosedPipe)
	if rows, _ := s.zshrcLaunchersLastSeen(ctx); len(rows) != 1 || rows[0].MachineID != "server" {
		t.Fatalf("excluded machine visible during write failure: %+v", rows)
	}
	s.hub = unavailableRoomDevices{f, io.ErrClosedPipe}
	if rows, _ := s.zshrcLaunchersLastSeen(ctx); len(rows) != 1 || rows[0].MachineID != "server" {
		t.Error("disconnect revived the alias while its exclusion was uncommitted")
	}
	s.hub = f
	store.setFailPut(nil)
	s.zshrcLaunchersLastSeen(ctx) // The same authoritative inventory must still commit.
	var meta map[string]struct{ Excluded bool }
	if ok, err := store.Setting(ctx, launchersMetaKey, &meta); err != nil || !ok || !meta["alias"].Excluded {
		t.Errorf("identical inventory did not persist the exclusion: %v", err)
	}
	f.devices, f.devicesOther = []Device{}, nil
	checkOfflineLauncherScope(t, "memory", s)
	checkOfflineLauncherScope(t, "restored", newServiceOn(t, f, store))
}

func checkOfflineLauncherScope(t *testing.T, phase string, s *Service) {
	t.Helper()
	rows, _ := s.zshrcLaunchersLastSeen(t.Context())
	valid := s.tierLauncherCheck(t.Context(), "valid") == nil
	stale := s.tierLauncherCheck(t.Context(), "stale") == nil
	t.Logf("%s: machines=%d valid=%t stale=%t", phase, len(rows), valid, stale)
	if len(rows) != 1 || rows[0].MachineID != "server" || rows[0].Sync.State != "offline" || rows[0].Sync.SyncedAt == nil || !valid || stale {
		t.Errorf("%s: wrong launcher visibility", phase)
	}
}

func TestPartialLauncherRefreshKeepsConcurrentAnswers(t *testing.T) {
	for _, tc := range []struct{ state, want string }{{"ok", "slow-new"}, {"error", "prior"}} {
		t.Run(tc.state, func(t *testing.T) {
			s, f, store := modelService(t)
			f.devices = []Device{{ID: "slow", Online: true}, {ID: "fast", Online: true}}
			f.sessions["slow"], f.sessions["fast"] = nil, nil
			f.zshrc = map[string][]proto.Launcher{"slow": {{Name: "prior"}}, "fast": {{Name: "old"}}}
			f.rcFiles = map[string]string{"slow": "~/.zshrc", "fast": "~/.zshrc"}
			before := s.zshrcLaunchers(t.Context(), true)
			f.zshrc["slow"], f.zshrc["fast"] = []proto.Launcher{{Name: "slow-new"}}, []proto.Launcher{{Name: "fast-new"}}
			f.rcFiles["fast"] = "~/.bashrc"
			if tc.state == "error" {
				delete(f.zshrc, "slow")
			}

			var slow, fast []zshrcLaunchers
			synctest.Test(t, func(t *testing.T) {
				gate := make(chan struct{})
				f.launcherGate = gate
				go func() { slow = s.zshrcLaunchers(t.Context(), true, "slow") }()
				synctest.Wait() // The first scan has its snapshot and is waiting for the node.
				f.launcherGate = nil
				fast = s.zshrcLaunchers(t.Context(), true, "fast")
				close(gate)
				synctest.Wait() // Finish the write before the test cancels its context.
			})
			if len(fast) != 2 || len(fast[1].Launchers) != 1 || fast[1].Launchers[0].Name != "fast-new" || fast[1].Sync.SyncedAt == nil {
				t.Fatalf("fast refresh: %+v", fast)
			}
			check := func(where string, rows []zshrcLaunchers) {
				t.Helper()
				if len(rows) != 2 || len(rows[0].Launchers) != 1 || len(rows[1].Launchers) != 1 {
					t.Fatalf("%s: %+v", where, rows)
				}
				first, second := rows[0], rows[1]
				t.Logf("%s: %s, %s (%s)", where, first.Launchers[0].Name, second.Launchers[0].Name, second.Sync.RCFile)
				if first.Launchers[0].Name != tc.want ||
					second.Launchers[0].Name != "fast-new" || second.Sync.RCFile != "~/.bashrc" || second.Sync.Shell != "bash" ||
					second.Sync.SyncedAt == nil || !second.Sync.SyncedAt.Equal(*fast[1].Sync.SyncedAt) {
					t.Errorf("%s: lost a completed scan", where)
				}
				if tc.state == "error" && (first.Sync.SyncedAt == nil || !first.Sync.SyncedAt.Equal(*before[0].Sync.SyncedAt)) {
					t.Errorf("%s: failed scan changed the last success time", where)
				}
			}
			check("return", slow)
			memory, _ := s.zshrcLaunchersLastSeen(t.Context())
			check("memory", memory)
			if memory[1].Sync.State != "ok" || memory[0].Sync.State != tc.state {
				t.Errorf("scan states: %+v", memory)
			}
			restored, _ := newServiceOn(t, f, store).zshrcLaunchersLastSeen(t.Context())
			check("restored", restored)
		})
	}
}

func TestLauncherRefreshPublishesOnlyCommittedSnapshots(t *testing.T) {
	f, store := newFakeHub().withMachine(), newSettingsFaultStore()
	s := newServiceOn(t, f, store)
	f.zshrc = map[string][]proto.Launcher{"server": {{Name: "before"}}}
	f.rcFiles = map[string]string{"server": "~/.zshrc"}
	s.zshrcLaunchers(t.Context(), true)
	store.failSecondPut = true
	f.zshrc["server"], f.rcFiles["server"] = []proto.Launcher{{Name: "after"}}, "~/.bashrc"
	s.zshrcLaunchers(t.Context(), true, "server")
	for phase, service := range map[string]*Service{"memory": s, "restored": newServiceOn(t, f, store)} {
		rows, _ := service.zshrcLaunchersLastSeen(t.Context())
		if len(rows) != 1 || len(rows[0].Launchers) != 1 || rows[0].Launchers[0].Name != "before" || rows[0].Sync.RCFile != "~/.zshrc" {
			t.Errorf("%s: uncommitted list or metadata: %+v", phase, rows)
		}
	}
}

// A machine that answered before and is offline now keeps its launchers, marked stale, with its rc file.
func TestOfflineMachinesLaunchersAreStale(t *testing.T) {
	s, f, _ := modelService(t)
	f.mu.Lock()
	f.devices = []Device{{ID: "away", Name: "Away", Online: true, Reachable: true}}
	f.zshrc = map[string][]proto.Launcher{"away": {{Name: "kcc", BaseURL: "https://gw.example.com", Source: "zshrc"}}}
	f.sessions["away"] = nil
	f.mu.Unlock()
	if code, raw := launcherCall(t, s, "GET", "/api/v1/launchers", ""); code != 200 {
		t.Fatal(code, raw)
	}
	f.mu.Lock()
	f.devices = []Device{{ID: "away", Name: "Away"}}
	f.mu.Unlock()
	var raw string
	waitFor(t, "the offline launcher refresh", func() bool {
		_, raw = launcherCall(t, s, "GET", "/api/v1/launchers", "")
		var res struct {
			Launchers []LauncherView `json:"launchers"`
			Sync      []LauncherSync `json:"sync"`
		}
		_ = json.Unmarshal([]byte(raw), &res)
		i := slices.IndexFunc(res.Launchers, func(v LauncherView) bool { return v.Name == "kcc" })
		return i >= 0 && slices.Equal(res.Launchers[i].Stale, []string{"away"}) && slices.Equal(res.Launchers[i].RCFiles, []string{"~/.zshrc"}) &&
			len(res.Sync) == 1 && res.Sync[0].State == "offline" && res.Sync[0].SyncedAt != nil
	})
}

// A restored snapshot still names an offline machine before its background refresh can answer (#3198).
func TestRestoredLauncherListKeepsOfflineStale(t *testing.T) {
	s, f, _ := modelService(t)
	f.mu.Lock()
	f.devices = []Device{{ID: "away", Name: "Away", Online: true, Reachable: true}}
	f.zshrc = map[string][]proto.Launcher{"away": {{Name: "kcc", BaseURL: "https://gw.example.com", Source: "zshrc"}}}
	f.sessions["away"] = nil
	f.mu.Unlock()
	_ = s.zshrcLaunchers(t.Context(), true)
	s.models.zshrcMu.Lock()
	s.models.zshrc, s.models.zshrcSync = nil, nil
	s.models.zshrcMu.Unlock()
	f.mu.Lock()
	f.devices = []Device{{ID: "away", Name: "Away"}}
	f.mu.Unlock()

	code, raw := launcherCall(t, s, "GET", "/api/v1/launchers", "")
	var res struct {
		Launchers []LauncherView `json:"launchers"`
		Sync      []LauncherSync `json:"sync"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &res) != nil {
		t.Fatalf("%d %s", code, raw)
	}
	i := slices.IndexFunc(res.Launchers, func(v LauncherView) bool { return v.Name == "kcc" })
	if i < 0 || !slices.Equal(res.Launchers[i].Stale, []string{"away"}) {
		t.Fatalf("the restored row lost its offline mark: %s", raw)
	}
	if len(res.Sync) != 1 || res.Sync[0].State != "offline" || res.Sync[0].SyncedAt == nil {
		t.Fatalf("the restored sync lost its offline state: %+v", res.Sync)
	}
}

// A slow node never holds the list: the last snapshot answers while one refresh runs behind it (#3198).
func TestLauncherListAnswersLastSeenWhileRefreshRuns(t *testing.T) {
	s, f, _ := modelService(t)
	f.mu.Lock()
	f.devices = []Device{{ID: "box", Online: true, Reachable: true}, {ID: "slow", Online: true, Reachable: true}}
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "before"}}, "slow": {}}
	for _, id := range []string{"box", "slow"} {
		f.sessions[id] = nil
	}
	f.mu.Unlock()
	_ = s.zshrcLaunchers(t.Context(), true) // prime the last-seen snapshot without the route under test
	s.models.zshrcMu.Lock()
	s.models.zshrc, s.models.zshrcSync = nil, nil // a restart keeps the persisted snapshot, not the memory
	s.models.zshrcMu.Unlock()

	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(release)
	f.mu.Lock()
	f.zshrc = map[string][]proto.Launcher{"box": {{Name: "after"}}, "slow": {}}
	f.launcherGate = gate
	f.mu.Unlock()

	type answer struct {
		code int
		raw  string
	}
	asyncCall := func() <-chan answer {
		ch := make(chan answer, 1)
		go func() {
			r := httptest.NewRequest("GET", "/api/v1/launchers", strings.NewReader(""))
			ctx, cancel := context.WithCancel(r.Context())
			recorder := httptest.NewRecorder()
			s.ServeHTTP(recorder, r.WithContext(ctx))
			cancel() // the background refresh must outlive the client request
			ch <- answer{recorder.Code, recorder.Body.String()}
		}()
		return ch
	}
	await := func(ch <-chan answer) answer {
		t.Helper()
		select {
		case a := <-ch:
			return a
		case <-time.After(2 * time.Second):
			t.Fatal("the list waited for the gated node instead of answering last seen")
			return answer{}
		}
	}

	countCalls := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		calls := 0
		for _, call := range f.calls {
			if call.Method == DeviceLaunchersList {
				calls++
			}
		}
		return calls
	}
	first := await(asyncCall())
	waitFor(t, "the background refresh to reach both nodes", func() bool { return countCalls() >= 4 })
	second := await(asyncCall())
	for _, a := range []answer{first, second} {
		if a.code != http.StatusOK || !strings.Contains(a.raw, "before") || strings.Contains(a.raw, "after") {
			t.Fatalf("cached answer: %d %s", a.code, a.raw)
		}
	}
	if calls := countCalls(); calls != 4 { // two to prime, then one per machine for the single background refresh
		t.Fatalf("launchers.list calls = %d, want 4 (concurrent reads started another refresh)", calls)
	}

	release()
	waitFor(t, "the refreshed launcher snapshot", func() bool {
		snapshot, _ := s.zshrcLaunchersLastSeen(t.Context())
		for _, machine := range snapshot {
			for _, launcher := range machine.Launchers {
				if launcher.Name == "after" {
					return true
				}
			}
		}
		return false
	})
	code, raw := launcherCall(t, s, "GET", "/api/v1/launchers", "")
	if code != http.StatusOK || !strings.Contains(raw, "after") {
		t.Fatalf("the refreshed snapshot did not reach the route: %d %s", code, raw)
	}
}
