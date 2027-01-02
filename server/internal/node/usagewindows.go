package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	agydriver "github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/usagewindows"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Node usage snapshots combine local files and observations from sessions.
const (
	usageWindowsMaxAge   = 3 * 24 * time.Hour
	usageWindowsTail     = 512 << 10 // how much of a rollout's end is searched for the last token_count
	usageWindowsScan     = 12        // rollouts looked into per Codex home
	agyUsagePollCooldown = 5 * time.Minute
	agyUsageTurnCooldown = time.Minute
	agyUsageTimeout      = 35 * time.Second
	agyUsageSource       = "runtime:agy"
)

type usageWindowsState struct {
	cache    *usagewindows.Cache
	agy      *usagewindows.Sampler
	agyRead  func(context.Context, string) (proto.UsageAccount, bool)
	mu       sync.Mutex
	off      bool // the hub said usage_windows false
	at       time.Time
	accounts map[string]proto.UsageNodeAccount // by source ("codex:<source digest>", "claude:<file>")
}

func (n *Node) loadUsageWindows(now time.Time) {
	st := &n.usageWin
	st.cache = usagewindows.New(n.dir)
	accounts, err := st.cache.Load(now, usageWindowsMaxAge)
	if err != nil {
		n.logf("usage windows: read local cache: %v", err)
	}
	if len(accounts) != 0 {
		st.accounts = accounts
		st.at = now
	}
}

// saveUsageWindowsLocked serializes file replacements in the same order as the in-memory commits.
func (n *Node) saveUsageWindowsLocked() {
	st := &n.usageWin
	if st.cache != nil {
		if err := st.cache.Save(st.accounts); err != nil {
			n.logf("usage windows: write local cache: %v", err)
		}
	}
}

// setUsageWindows is the hub's word (node.configure usage_windows): whether the node reads the windows at all. Off
// forgets what was read.
func (n *Node) setUsageWindows(on bool) {
	st := &n.usageWin
	st.mu.Lock()
	st.off = !on
	agy := st.agy
	if !on {
		st.at, st.accounts = time.Time{}, nil
		n.saveUsageWindowsLocked()
	}
	st.mu.Unlock()
	if agy != nil {
		agy.SetEnabled(on)
	}
}

func (n *Node) stopUsageWindows() {
	st := &n.usageWin
	st.mu.Lock()
	agy := st.agy
	st.mu.Unlock()
	if agy != nil {
		agy.Stop()
	}
}

func (n *Node) agySampler() *usagewindows.Sampler {
	st := &n.usageWin
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.agy == nil {
		sample := st.agyRead
		if sample == nil {
			sample = n.sampleAgyUsage
		}
		st.agy = usagewindows.NewSampler(usagewindows.SamplerConfig{
			Timeout: agyUsageTimeout,
			Sample:  sample,
			OnSample: func(account proto.UsageAccount) {
				n.recordUsageSample(agyUsageSource, account, account.SampledAt)
			},
		})
		if st.off {
			st.agy.SetEnabled(false)
		}
		if cached, ok := st.accounts[agyUsageSource]; ok {
			st.agy.SeedLast(cached.SampledAt)
		}
	}
	return st.agy
}

// Refresh separately from the snapshot RPC: the CLI quota check can outlast the manager's poll timeout.
// When the cached Antigravity sample is missing or has any window whose reset time has already passed, shorten the
// cooldown to agyUsageTurnCooldown so reset windows refresh promptly instead of waiting 5 minutes.
func (n *Node) refreshAgyUsage(ctx context.Context, launcher string, minInterval time.Duration) {
	st := &n.usageWin
	now := time.Now()
	st.mu.Lock()
	hasCustom, off := st.agyRead != nil, st.off
	if cached, ok := st.accounts[agyUsageSource]; !ok || hasExpiredWindow(cached.Windows, now) {
		if minInterval > agyUsageTurnCooldown {
			minInterval = agyUsageTurnCooldown
		}
	}
	st.mu.Unlock()
	if off || (n.runtimeHost == nil && !hasCustom) {
		return
	}
	n.agySampler().Trigger(ctx, launcher, minInterval)
}

func hasExpiredWindow(windows []proto.UsageWindow, now time.Time) bool {
	for _, w := range windows {
		if w.ResetsAt != nil && !w.ResetsAt.After(now) {
			return true
		}
	}
	return false
}

func (n *Node) sampleAgyUsage(ctx context.Context, launcher string) (proto.UsageAccount, bool) {
	host := n.runtimeHost
	if host == nil {
		return proto.UsageAccount{}, false
	}
	cmd, ok := host.agyUsageCommand(launcher)
	if !ok {
		return proto.UsageAccount{}, false
	}
	return agydriver.ReadUsage(ctx, cmd, time.Now)
}

// usageSnapshot merges observations from local files with samples emitted by running sessions.
func (n *Node) usageSnapshot() proto.UsageSnapshot {
	st := &n.usageWin
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.off {
		return proto.UsageSnapshot{Accounts: []proto.UsageNodeAccount{}}
	}
	now := time.Now()
	homes := n.usageWindowCodexHomes()
	activeCodex := make(map[string]bool, len(homes))
	for _, home := range homes {
		activeCodex["codex:"+usagewindows.SourceDigest(realPath(home))] = true
	}
	found := n.collectUsageWindows(now, homes)
	st.accounts = usagewindows.Merge(st.accounts, found, now, usageWindowsMaxAge)
	st.at = now
	keys := make([]string, 0, len(st.accounts))
	for k := range st.accounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := proto.UsageSnapshot{Enabled: true, CollectedAt: st.at, Accounts: []proto.UsageNodeAccount{}}
	for _, k := range keys {
		// A rollout from an unconfigured or blocked home is historical, even while its cached reset time is still in the future.
		if strings.HasPrefix(k, "codex:") && !activeCodex[k] {
			continue
		}
		if a := st.accounts[k]; now.Sub(a.SampledAt) <= usageWindowsMaxAge {
			out.Accounts = append(out.Accounts, a)
		}
	}
	return out
}

// runtimeUsageWindows stores one local runtime's subscription snapshot beside the file sources. The runtime id and the
// launcher a report may name (usagewindows.RuntimeSource), rather than a process instance, are the source key: a
// companion restart replaces its previous report, and two launchers of one runtime keep one account each.
func (n *Node) runtimeUsageWindows(h *runtimeConn, params json.RawMessage, now time.Time) {
	if h.isDaemon() {
		return
	}
	var nodeAcct proto.UsageNodeAccount
	if json.Unmarshal(params, &nodeAcct) != nil {
		return
	}
	a := nodeAcct.UsageAccount
	var required struct {
		Windows []struct {
			UsedPercent *float64 `json:"used_percent"`
		} `json:"windows"`
	}
	// A missing or null number becomes a float64 zero, so check its presence at the raw event boundary too.
	if json.Unmarshal(params, &required) != nil || len(required.Windows) != len(a.Windows) {
		return
	}
	a.Provider = strings.TrimSpace(a.Provider)
	a.Name = strings.TrimSpace(a.Name)
	a.Plan = strings.TrimSpace(a.Plan)
	if a.Provider == "" || len(a.Provider) > 64 || a.Name == "" || len(a.Name) > 128 || len(a.Plan) > 128 ||
		a.SampledAt.IsZero() || now.Sub(a.SampledAt) > usageWindowsMaxAge || a.SampledAt.After(now.Add(5*time.Minute)) ||
		a.Windows == nil || len(a.Windows) > 32 {
		return
	}
	windows := make([]proto.UsageWindow, 0, len(a.Windows))
	for i, w := range a.Windows {
		if required.Windows[i].UsedPercent == nil || w.WindowMinutes <= 0 || len(w.Model) > 256 {
			return
		}
		w.Label, w.SampledAt = proto.WindowLabel(w.WindowMinutes), nil
		w.UsedPercent = usagewindows.ClampPercent(w.UsedPercent)
		if w.ResetsAt != nil {
			t := w.ResetsAt.UTC()
			w.ResetsAt = &t
		}
		windows = append(windows, w)
	}
	a.Windows = usagewindows.LiveWindows(windows, now)
	a.SampledAt = a.SampledAt.UTC()

	h.mu.Lock()
	source, named := usagewindows.RuntimeSource(h.hello.Runtime, a.Launchers)
	builtin := h.builtin != ""
	h.mu.Unlock()
	if !named {
		return
	}
	if builtin && validDeclaredSourceKey(nodeAcct.SourceKey) {
		n.recordUsageSampleWithKey(a.Provider+":"+nodeAcct.SourceKey, nodeAcct.SourceKey, a, now)
		return
	}
	n.recordUsageSample(source, a, now)
}

func validDeclaredSourceKey(key string) bool {
	if key == "" || len(key) > 128 || strings.TrimSpace(key) != key {
		return false
	}
	for _, r := range key {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// recordUsageSample keeps a as source's newest sample. A partial one keeps the windows it does not mention.
func (n *Node) recordUsageSample(source string, a proto.UsageAccount, now time.Time) {
	n.recordUsageSampleWithKey(source, source, a, now)
}

// recordUsageSampleWithKey stores a under mapKey while emitting wireSourceKey on UsageNodeAccount.SourceKey so a
// built-in runtime reporting for a file-backed home shares both the map key and the exact wire SourceKey (and row ID)
// with collectUsageWindows.
func (n *Node) recordUsageSampleWithKey(mapKey, wireSourceKey string, a proto.UsageAccount, now time.Time) {
	st := &n.usageWin
	st.mu.Lock()
	if st.off {
		st.mu.Unlock()
		return
	}
	if st.accounts == nil {
		st.accounts = map[string]proto.UsageNodeAccount{}
	}
	previous, ok := st.accounts[mapKey]
	if ok && a.SampledAt.Before(previous.SampledAt) {
		st.mu.Unlock()
		return
	}
	if a.Partial {
		a.Windows, a.Partial = usagewindows.Carry(a, previous.UsageAccount, now, usageWindowsMaxAge), false
	}
	if len(a.Windows) == 0 {
		delete(st.accounts, mapKey)
	} else {
		st.accounts[mapKey] = proto.UsageNodeAccount{UsageAccount: a, SourceKey: wireSourceKey}
	}
	st.at = now
	n.saveUsageWindowsLocked()
	st.mu.Unlock()
	if n.peer != nil {
		_ = n.peer.Notify(proto.EventUsageWindowsChanged, map[string]any{})
	}
}

// collectUsageWindows reads the local files of every source once.
func (n *Node) collectUsageWindows(now time.Time, homes []string) map[string]proto.UsageNodeAccount {
	out := map[string]proto.UsageNodeAccount{}
	for _, home := range homes {
		if a, ok := codexUsageAccount(home, now); ok {
			source := usagewindows.SourceDigest(realPath(home))
			out["codex:"+source] = proto.UsageNodeAccount{UsageAccount: a, SourceKey: source}
		}
	}
	files, _ := filepath.Glob(filepath.Join(n.dir, "usage", "claude*.json"))
	for _, p := range physicalUsagePaths(files) {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 || now.Sub(st.ModTime()) > usageWindowsMaxAge {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if a, ok := usagewindows.ParseClaudeStatusLimits(data, st.ModTime(), now); ok {
			source := "claude:" + filepath.Base(p)
			out[source] = proto.UsageNodeAccount{UsageAccount: a, SourceKey: source}
		}
	}
	return out
}

// Prefer explicitly configured homes and live discovery over the inventory kept for session reconnects.
func (n *Node) usageWindowCodexHomes() []string {
	r := n.codices
	if r == nil || n.sessionScope != nil {
		return []string{n.codexHome()}
	}
	r.mu.Lock()
	homes := []string{n.codexHome()}
	appendActive := func(list []string) {
		for _, h := range list {
			if h != "" && !r.blocks(h) {
				homes = append(homes, h)
			}
		}
	}
	if r.usageHomes == nil {
		appendActive(r.config.Homes)
	} else {
		appendActive(r.usageHomes)
		if r.config.Discovery == nil || *r.config.Discovery {
			appendActive(r.discoveredUsageHomes)
		}
	}
	r.mu.Unlock()
	return physicalUsagePaths(homes)
}

func physicalUsagePaths(paths []string) []string {
	seen := map[string]bool{}
	return slices.DeleteFunc(paths, func(path string) bool {
		path = realPath(path)
		duplicate := seen[path]
		seen[path] = true
		return duplicate
	})
}

// usageCodexHomes are the default and registered Codex homes.
func (n *Node) usageCodexHomes() []string {
	homes := []string{n.codexHome()}
	if r := n.codices; r != nil {
		r.mu.Lock()
		for _, h := range r.config.Homes {
			if h != "" && !slices.Contains(homes, h) {
				homes = append(homes, h)
			}
		}
		r.mu.Unlock()
	}
	return homes
}

// codexUsageAccount is the account a Codex home is signed in to, as the newest sample of its rollouts saw it. The
// rollouts come newest file first, and a file last written before a sample cannot hold a newer one.
func codexUsageAccount(home string, now time.Time) (proto.UsageAccount, bool) {
	var newest usagewindows.CodexSample
	for i, r := range rollouts(home) {
		if i >= usageWindowsScan || now.Sub(r.mtime) > usageWindowsMaxAge || r.mtime.Before(newest.At) {
			break
		}
		if s, ok := usagewindows.LastCodexSample(r.path, usageWindowsTail); ok && s.At.After(newest.At) {
			newest = s
		}
	}
	wins := usagewindows.LiveWindows(newest.Windows, now)
	if len(wins) == 0 || now.Sub(newest.At) > usageWindowsMaxAge {
		return proto.UsageAccount{}, false
	}
	return proto.UsageAccount{Provider: "codex", Name: usagewindows.CodexAccountName(newest.Plan), Plan: newest.Plan, Windows: wins, SampledAt: newest.At}, true
}
