package node

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
)

// Where each agent keeps its token usage and how to read it: an adapter per
// agent says which files hold it, which session a file belongs to (its launcher is the session's) and parses its lines
// (tokenuse). Append-only files are metered incrementally. Antigravity rewrites native steps, so both
// live usage and backfill project its current export by step index.

// usageAdapter is one agent's records of token usage.
type usageAdapter interface {
	// agent is the agent the records are of (proto.Session.Agent's names).
	agent() string
	// paths are the files that may hold usage written since since; usageFiles keeps those changed since then.
	paths(n *Node, since time.Time) []string
	// session is the session (or thread) the file at path belongs to.
	session(path string) string
	// parser reads one file's lines.
	parser() tokenuse.Parser
}

// usageAdapters are the agents whose usage this node meters from files, in the order their files are read (a request
// in two agents' files is counted in the first one's).
func (n *Node) usageAdapters() []usageAdapter {
	adapters := []usageAdapter{claudeUsage{}, codexUsage{tokenuse.Codex, (*Node).meteredCodexHomes}}
	if n.agyUsageEnabled() {
		adapters = append(adapters, agyUsage{})
	}
	return adapters
}

func (n *Node) agyUsageEnabled() bool {
	return n.usageFileWindows.Load() && n.sessionScope == nil
}

// agyUsage reads the native Antigravity exports in Persona's managed history.
type agyUsage struct{}

func (agyUsage) agent() string           { return tokenuse.Agy }
func (agyUsage) parser() tokenuse.Parser { return agy.UsageParser{} }

func (agyUsage) paths(n *Node, _ time.Time) []string {
	paths, _ := filepath.Glob(filepath.Join(noderunner.AgyHistory(n.dir), "brain", "*", agy.CompactTranscriptPath))
	return paths
}

func (agyUsage) session(path string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// agyUsageMeter retains each changed export's latest steps. It projects the
// window again with the current launchers, so late attribution replaces the
// earlier buckets without rereading the unchanged export.
type agyUsageMeter struct {
	files     map[string]agyUsageFile
	published map[usageKey]*proto.UsageBucket
}

type agyUsageFile struct {
	info    os.FileInfo
	records map[string]tokenuse.Record
}

func (a *agyUsageMeter) window(ctx context.Context, files []usagePath, cutoff time.Time, launcherOf func(string, string) string) ([]proto.UsageBucket, bool) {
	if a.files == nil {
		a.files = make(map[string]agyUsageFile)
	}
	for _, f := range files {
		if f.ad.agent() != tokenuse.Agy || f.sameSnapshot(a.files[f.path].info) {
			continue
		}
		if snapshot, ok := f.agySnapshot(ctx, nil); ok {
			a.files[f.path] = snapshot
		}
	}
	m := newUsageMeter()
	m.launcherOf = launcherOf
	for path, f := range a.files {
		if !f.info.ModTime().After(cutoff) {
			delete(a.files, path)
			continue
		}
		m.addAgySnapshot((agyUsage{}).session(path), f, cutoff)
	}
	if ctx.Err() != nil || (a.published != nil && maps.EqualFunc(a.published, m.buckets, func(a, b *proto.UsageBucket) bool { return *a == *b })) {
		return nil, false
	}
	a.published = m.buckets
	out := make([]proto.UsageBucket, 0, len(m.buckets))
	for _, b := range m.buckets {
		out = append(out, *b)
	}
	return out, true
}

func (f usagePath) sameSnapshot(info os.FileInfo) bool {
	return info != nil && os.SameFile(f.st, info) && f.st.Size() == info.Size() && f.st.ModTime().Equal(info.ModTime())
}

func (f usagePath) agySnapshot(ctx context.Context, lim *readLimiter) (agyUsageFile, bool) {
	file, err := os.Open(f.path)
	if err != nil {
		return agyUsageFile{}, false
	}
	defer file.Close()
	var input io.Reader = io.NewSectionReader(file, 0, f.st.Size())
	if lim != nil {
		input = &limitedReader{ctx: ctx, r: input, lim: lim}
	}
	parser := f.ad.parser()
	records := make(map[string]tokenuse.Record)
	prefix := tokenuse.Agy + ":" + f.ad.session(f.path) + ":"
	eachLineAt(input, func(line []byte, _, _ int64) bool {
		if r, ok := parser.Line(line); ok {
			r.Key = prefix + r.Key
			records[r.Key] = r
		}
		return ctx.Err() == nil
	})
	info, err := file.Stat()
	if err != nil || !f.sameSnapshot(info) || ctx.Err() != nil {
		return agyUsageFile{}, false
	}
	return agyUsageFile{info: info, records: records}, true
}

func (m *usageMeter) addAgySnapshot(session string, f agyUsageFile, cutoff time.Time) {
	uf := &usageFile{session: session}
	for _, r := range f.records {
		m.add(uf, r, cutoff)
	}
}

// usageLauncher resolves native identities against the inventories for this scan.
func (n *Node) usageLauncher() func(agent, id string) string {
	codexLaunchers := codex.StoredThreadLaunchers(noderunner.CodexStatePath(n.dir, tokenuse.Codex))
	var agyLaunchers map[string]string
	if n.agyUsageEnabled() {
		agyLaunchers = agyruntime.StoredConversationLaunchers(noderunner.AgyStatePath(n.dir))
	}
	return func(agent, id string) string {
		switch agent {
		case tokenuse.Agy:
			return agyLaunchers[id]
		case tokenuse.Codex:
			if launcher, managed := codexLaunchers[id]; managed {
				return launcher
			}
		}
		state, _ := n.state.Get(id)
		return state.Launcher
	}
}

// usageAgents are the agents this node meters.
func (n *Node) usageAgents() []string {
	var out []string
	for _, ad := range n.usageAdapters() {
		out = append(out, ad.agent())
	}
	return out
}

// claudeUsage: Claude Code's transcripts in every config directory, their subagents' and their workflow runs' agents'
// (projectTranscripts).
type claudeUsage struct{}

func (claudeUsage) agent() string                       { return tokenuse.Claude }
func (claudeUsage) paths(n *Node, _ time.Time) []string { return n.projectTranscripts() }
func (claudeUsage) parser() tokenuse.Parser             { return tokenuse.ClaudeParser() }
func (claudeUsage) session(path string) string          { return claudeUsageSession(path) }

// claudeUsageSession is a Claude Code transcript's session: its name (<id>.jsonl), the session folder over a
// subagent's (<id>/subagents/agent-….jsonl) or a workflow run's agent's (<id>/subagents/workflows/<run>/agent-….jsonl).
func claudeUsageSession(path string) string {
	if dir := filepath.Dir(path); filepath.Base(dir) == "subagents" {
		return filepath.Base(filepath.Dir(dir))
	}
	if runs := filepath.Dir(filepath.Dir(path)); filepath.Base(runs) == "workflows" && filepath.Base(filepath.Dir(runs)) == "subagents" {
		return filepath.Base(filepath.Dir(filepath.Dir(runs)))
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

// codexUsage: the rollouts of Codex (every Codex home: the default and the registered ones), every file: each segment of a continued thread (rolloutSegments; the session list follows a
// thread's newest), and for a backfill reaching further back than the session list's two weeks every rollout on disk.
type codexUsage struct {
	name  string
	homes func(*Node) []string
}

func (c codexUsage) agent() string           { return c.name }
func (c codexUsage) parser() tokenuse.Parser { return tokenuse.CodexParser(c.name) }

func (c codexUsage) paths(n *Node, since time.Time) []string {
	var out []string
	seen, homes := map[string]bool{}, map[string]bool{}
	for _, home := range c.homes(n) {
		key := home
		if real, err := filepath.EvalSymlinks(home); err == nil {
			key = real // a registered home that is another's under a link: read once
		}
		if homes[key] {
			continue
		}
		homes[key] = true
		var paths []string
		if time.Since(since) > codexWindow-time.Hour {
			paths = codex.AllRolloutPaths(home)
		} else {
			for _, r := range rolloutSegments(home) {
				paths = append(paths, r.path)
			}
		}
		for _, p := range paths {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// meteredCodexHomes are the Codex homes whose usage is metered: every one (usageCodexHomes), or a session scope's own.
func (n *Node) meteredCodexHomes() []string {
	if n.sessionScope != nil {
		return []string{n.codexHome()}
	}
	return n.usageCodexHomes()
}

// session is a rollout's thread: the id its name ends with, before a continued segment's own (rolloutID).
func (codexUsage) session(path string) string {
	if id := codex.RolloutID(path); id != "" {
		return id
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}
