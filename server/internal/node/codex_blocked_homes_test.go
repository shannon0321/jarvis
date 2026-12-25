package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Codex homes the user keeps out on a computer (persona_settings agents.blocked_codex_homes, node.configure
// codex_homes_blocked): an automation or another program runs Codex with a CODEX_HOME of its own, and its threads
// crowded Agents. The node must not look in such a home, connect to its app-servers or list its threads, also when the
// hub hands it the home it remembered from before the block.

const blockedThread = "22222222-3333-4444-5555-666666666666"

// codexReports records the inventories the node reports to the hub, as JSON.
func codexReports(n *Node) func() []string {
	var mu sync.Mutex
	var got []string
	n.codices.report = func(c proto.CodexConfig) {
		b, _ := json.Marshal(c)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

func TestBlockedCodexHomeLeavesTheInventoryTheHubHands(t *testing.T) {
	n := remoteTestNode(t)
	reports := codexReports(n)
	base := t.TempDir()
	work, bot := filepath.Join(base, "work"), filepath.Join(base, "automation", "bot")
	day := time.Now().Add(-time.Hour)
	writeRollout(t, work, remoteRaw, "/src/app", day, day)
	writeRollout(t, bot, blockedThread, "/srv/bot", day, day)
	workHome, botHome := filepath.Join(work, ".codex"), filepath.Join(bot, ".codex")
	// What the hub kept from before the block, with the patterns the manager keeps, in one node.configure.
	kept := proto.CodexConfig{Homes: []string{workHome, botHome}, Servers: []proto.CodexServer{{ID: "bot", Home: botHome,
		Endpoint: "unix://" + filepath.Join(botHome, "app-server-control", "app-server-control.sock")}}}
	if _, err := request(t, n, "node.configure", map[string]any{"machine_id": "box", "codex": kept,
		"codex_homes_blocked": []string{filepath.Join(base, "automation") + "/*"}}); err != nil {
		t.Fatal(err)
	}

	canonWork, canonBot := codex.CanonicalHome(workHome, n.home), codex.CanonicalHome(botHome, n.home)
	inv := n.codexInventory()
	if !slices.Contains(inv.Homes, canonWork) || slices.Contains(inv.Homes, canonBot) {
		t.Fatalf("homes %v: want %s and not the blocked %s", inv.Homes, canonWork, canonBot)
	}
	if slices.ContainsFunc(inv.Servers, func(s proto.CodexServer) bool { return s.Home == canonBot }) {
		t.Fatalf("the blocked home's app-server is kept: %v", inv.Servers)
	}
	var threads []string
	for _, s := range n.codexSessions(map[string]bool{}) {
		threads = append(threads, s.SourceThreadID)
	}
	if !slices.Contains(threads, remoteRaw) || slices.Contains(threads, blockedThread) {
		t.Fatalf("listed threads %v: want the user's %s and not the blocked home's %s", threads, remoteRaw, blockedThread)
	}
	// The hub is told, with the patterns, so it drops what it kept of the home too.
	sent := reports()
	if len(sent) == 0 {
		t.Fatal("no inventory reported to the hub")
	}
	if last := sent[len(sent)-1]; !strings.Contains(last, `"blocked_homes"`) || strings.Contains(last, canonBot) {
		t.Fatalf("the hub was told %s", last)
	}
}

func TestBlockedCodexHomeAppServerIsNeverDialed(t *testing.T) {
	n := remoteTestNode(t)
	bot := filepath.Join(t.TempDir(), "automation", "bot")
	if err := os.MkdirAll(bot, 0o700); err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	f := &remoteFixture{home: bot}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		f.serve(w, r)
	}))
	defer server.Close()
	spec := proto.CodexServer{ID: "bot", Home: codex.CanonicalHome(bot, n.home), Endpoint: "ws" + strings.TrimPrefix(server.URL, "http")}
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{filepath.Dir(bot) + "/*"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.ensureCodexRemote(ctx, spec) // what runCodex does for every server it lists
	n.codices.mu.Lock()
	c := n.codices.remotes[spec.ID]
	n.codices.mu.Unlock()
	if c != nil {
		c.close()
		t.Fatal("the node connected to a blocked home's app-server")
	}
	if dials.Load() != 0 {
		t.Fatalf("the blocked home's app-server was dialed %d times", dials.Load())
	}
	// The hub handing it again does not bring it back: runCodex would dial it.
	if _, err := request(t, n, "node.configure", map[string]any{"codex": proto.CodexConfig{Servers: []proto.CodexServer{spec}}}); err != nil {
		t.Fatal(err)
	}
	if inv := n.codexInventory(); slices.ContainsFunc(inv.Servers, func(s proto.CodexServer) bool { return s.ID == spec.ID }) {
		t.Fatalf("the blocked home's app-server is listed again: %v", inv.Servers)
	}
}

func TestBlockedCodexHomeProcessesAreNotLookedAt(t *testing.T) {
	n := remoteTestNode(t)
	base := t.TempDir()
	day := time.Now().Add(-time.Hour)
	writeRollout(t, filepath.Join(base, "automation", "bot"), blockedThread, "/srv/bot", day, day)
	bot := filepath.Join(base, "automation", "bot", ".codex")
	work := filepath.Join(base, "work", ".codex")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(rolloutPath(bot, blockedThread)) // the automation's Codex holds its rollout open
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	n.codices.scan = func() []codexProcess {
		return []codexProcess{{pid: os.Getpid(), home: bot, endpoint: "ws://127.0.0.1:9"}, {pid: os.Getpid(), home: work, endpoint: "ws://127.0.0.1:8"}}
	}
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{filepath.Join(base, "automation") + "/*"}}); err != nil {
		t.Fatal(err)
	}
	n.discoverCodex()

	canonBot, canonWork := codex.CanonicalHome(bot, n.home), codex.CanonicalHome(work, n.home)
	inv := n.codexInventory()
	if slices.Contains(inv.Homes, canonBot) || slices.ContainsFunc(inv.Servers, func(s proto.CodexServer) bool { return s.Home == canonBot }) {
		t.Fatalf("the blocked home was discovered: homes %v, servers %v", inv.Homes, inv.Servers)
	}
	if !slices.Contains(inv.Homes, canonWork) || !slices.ContainsFunc(inv.Servers, func(s proto.CodexServer) bool { return s.Home == canonWork }) {
		t.Fatalf("an unblocked home was not discovered: homes %v, servers %v", inv.Homes, inv.Servers)
	}
	n.codices.mu.Lock()
	defer n.codices.mu.Unlock()
	for id, s := range n.codices.threads {
		if s.home == canonBot {
			t.Fatalf("thread %s of the blocked home was registered from its open rollout", id)
		}
	}
}

func TestBlockingACodexHomeClosesItsConnectionUntilUnblocked(t *testing.T) {
	n := remoteTestNode(t)
	reports := codexReports(n)
	if _, err := request(t, n, "node.configure", map[string]any{"machine_id": "box", "codex": proto.CodexConfig{}}); err != nil {
		t.Fatal(err)
	}
	bot := filepath.Join(t.TempDir(), "automation", "bot")
	if err := os.MkdirAll(bot, 0o700); err != nil {
		t.Fatal(err)
	}
	_, c := connectRemoteFixture(t, n, bot, "bot")
	id := n.registerCodex(bot, blockedThread, "")
	if id == "" {
		t.Fatal("fixture: the thread was not registered")
	}
	before := len(reports())
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{"*automation*"}}); err != nil {
		t.Fatal(err)
	}
	n.codices.mu.Lock()
	still := n.codices.remotes["bot"]
	n.codices.mu.Unlock()
	if still != nil {
		t.Fatal("the blocked home's app-server connection is kept")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("the blocked home's app-server connection was not closed")
	}
	if _, ok := n.codexSource(id); ok {
		t.Fatal("the blocked home's thread is still registered")
	}
	if sent := reports(); len(sent) == before || strings.Contains(sent[len(sent)-1], codex.CanonicalHome(bot, n.home)) {
		t.Fatalf("the hub was not told without the home: %v", sent[before:])
	}
	// The computer's own default home is never blocked, whatever the patterns say.
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{filepath.Dir(n.codexHome())}}); err != nil {
		t.Fatal(err)
	}
	if n.registerCodex(n.codexHome(), remoteRaw, "") != remoteRaw {
		t.Fatal("the default Codex home was blocked")
	}
	// Unblocked, its threads are registered again.
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{}}); err != nil {
		t.Fatal(err)
	}
	if n.registerCodex(bot, blockedThread, "") != id {
		t.Fatal("the unblocked home's thread was not registered again")
	}
}

// Discovery looks at the processes it found without holding the registry: patterns that arrive meanwhile must win over
// what it found before them, or it writes the home, its app-server and its pane back and reports them to the hub.
func TestCodexHomeBlockedWhileDiscoveryLooksStaysOut(t *testing.T) {
	n := remoteTestNode(t)
	reports := codexReports(n)
	if _, err := request(t, n, "node.configure", map[string]any{"machine_id": "box", "codex": proto.CodexConfig{}}); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	day := time.Now().Add(-time.Hour)
	writeRollout(t, filepath.Join(base, "automation", "bot"), blockedThread, "/srv/bot", day, day)
	bot := filepath.Join(base, "automation", "bot", ".codex")
	canonBot := codex.CanonicalHome(bot, n.home)
	n.codices.scan = func() []codexProcess {
		return []codexProcess{{pid: 4242, home: bot, endpoint: "ws://127.0.0.1:9", pane: "w1:p1"}}
	}
	n.codices.open = func([]codexProcess) map[int][]string {
		// The block lands while discovery, which found the process before it, reads what the process holds open.
		if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{filepath.Join(base, "automation") + "/*"}}); err != nil {
			t.Error(err)
		}
		return map[int][]string{4242: {realPath(rolloutPath(bot, blockedThread))}}
	}
	n.discoverCodex()

	inv := n.codexInventory()
	if slices.Contains(inv.Homes, canonBot) || slices.ContainsFunc(inv.Servers, func(s proto.CodexServer) bool { return s.Home == canonBot }) {
		t.Fatalf("discovery wrote the home blocked while it looked back: homes %v, servers %v", inv.Homes, inv.Servers)
	}
	n.codices.mu.Lock()
	for pane, home := range n.codices.byPane {
		if home == canonBot {
			t.Errorf("pane %s kept for the blocked home", pane)
		}
	}
	for id, s := range n.codices.threads {
		if s.home == canonBot {
			t.Errorf("thread %s of the blocked home registered", id)
		}
	}
	n.codices.mu.Unlock()
	if sent := reports(); len(sent) == 0 || strings.Contains(sent[len(sent)-1], canonBot) {
		t.Fatalf("the hub was told the blocked home again: %v", sent)
	}
	// A control socket found for the home before the block is not added either (the socket half of discovery).
	if n.codices.discovered(canonBot, "unix://"+filepath.Join(canonBot, "app-server-control", "app-server-control.sock"),
		func(proto.CodexServer) bool { return false }) {
		t.Fatal("discovery added a blocked home's control socket")
	}
}

// The session list and runCodex read the homes of an inventory taken before they look in them: a home blocked in
// between is neither listed on disk nor its databases opened.
func TestHomeBlockedAfterTheListTookItsHomesIsNotRead(t *testing.T) {
	n := remoteTestNode(t)
	base := t.TempDir()
	day := time.Now().Add(-time.Hour)
	writeRollout(t, filepath.Join(base, "automation", "bot"), blockedThread, "/srv/bot", day, day)
	bot := codex.CanonicalHome(filepath.Join(base, "automation", "bot", ".codex"), n.home)
	writeCodexApp(t, bot, "/srv/bot", codexAppSchema+codexAppRow(appChat, "", "/srv/bot", "A request", time.Now(), 0))
	if _, err := request(t, n, "node.configure", map[string]any{"codex": proto.CodexConfig{Homes: []string{bot}}}); err != nil {
		t.Fatal(err)
	}
	taken := n.codexInventory() // what the list or runCodex goes through
	if !slices.Contains(taken.Homes, bot) {
		t.Fatalf("fixture: homes %v", taken.Homes)
	}
	if _, err := request(t, n, "node.configure", map[string]any{"codex_homes_blocked": []string{"*automation*"}}); err != nil {
		t.Fatal(err)
	}
	for _, home := range taken.Homes {
		n.registerRollouts(home)
		n.registerCodexAppThreads(home, nil)
	}
	listed := codexRolloutIndex.HasHome(bot)
	opened := codexAppDBs.Has(bot)
	if listed || opened {
		t.Fatalf("the blocked home was read: rollouts listed %v, App database opened %v", listed, opened)
	}
}

// Unblocked while the computer was away: the manager hands no patterns, the hub's record still names them. The node
// reports, so the hub stops leaving those homes out, at the hand-over and on a later configure alike.
func TestUnblockedWhileAwayClearsTheHubsPatterns(t *testing.T) {
	n := remoteTestNode(t)
	reports := codexReports(n)
	kept := map[string]any{"blocked_homes": []string{"/srv/automation/*"}, "homes": []string{"/srv/automation/bot"}}
	if _, err := request(t, n, "node.configure", map[string]any{"machine_id": "box", "codex": kept, "codex_homes_blocked": []string{}}); err != nil {
		t.Fatal(err)
	}
	sent := reports()
	if len(sent) == 0 || strings.Contains(sent[len(sent)-1], "blocked_homes") {
		t.Fatalf("the hub was not told the patterns are gone: %v", sent)
	}
	// Handed already, a configure whose record is stale is reported too.
	if _, err := request(t, n, "node.configure", map[string]any{"codex": kept}); err != nil {
		t.Fatal(err)
	}
	if again := reports(); len(again) == len(sent) || strings.Contains(again[len(again)-1], "blocked_homes") {
		t.Fatalf("a stale record handed again was not reported: %v", again[len(sent):])
	}
}
