package node

import (
	"bytes"
	"context"
	"hash/fnv"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sysmon"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Token usage of every agent on this machine, for the Dynamic Island's TPM / today's tokens / requests.
// The agents' records are the record: each agent's adapter (usage_adapters.go) says which files hold its usage and
// parses them (tokenuse): Claude Code writes each reply's usage on its assistant lines (main and subagent files), Codex
// and compatible variants a token_count event per request. The meter reads only what the files gained since the last
// scan, sums it per minute and model for the last usageWindow, and reports changed minutes to the hub as "usage".
// A node starts with the hub connection, so a fresh meter re-reads the window from the files and sends it whole
// ("full"): nothing is stored, and restarting either side recounts the same numbers; the manager keeps the week.
// Runtime reports are separate deltas (runtime_usage.go).
//
// Each bucket also says which launcher ran it (the session's, as Persona started it; "" for one typed in a terminal)
// and which agent (its adapter's), and a reply is counted once in the window even when it is in more than one file: a
// fork (Claude Code's --fork-session, Codex's fork) copies the history it starts from, timestamps and all, into the
// new file.

const (
	usageWindow  = 26 * time.Hour // "today" in any time zone, and the hour before
	usageEvery   = 10 * time.Second
	usageMaxRead = 64 << 20 // per file and scan; a backlog continues on the next scan
	usageMaxLine = 16 << 20 // longer lines (pictures) are skipped: usage lines are small
)

type usageKey struct {
	minute   int64
	model    string
	launcher string
	agent    string
}

type usageFile struct {
	info    os.FileInfo
	session string // its session or thread id (usageAdapter.session)
	off     int64
	parser  tokenuse.Parser
	// The request of the file's latest record that was not More: skip, it was not counted (before the window, after
	// the backfill's end, a copy counted in another file), so its More records are not either; else at, its bucket.
	skip bool
	at   usageKey
}

type usageMeter struct {
	files   map[string]*usageFile
	buckets map[usageKey]*proto.UsageBucket
	dirty   map[usageKey]bool
	// counted: every reply counted in the window (its record's Key: Claude's message id, Codex's timestamp and running
	// total), and the minute it is in, so a fork's copy of it in another file is not counted again.
	counted map[string]int64
	// launcherOf resolves a session or native ID ("" unknown); nil: none.
	launcherOf func(agent, id string) string
	sent       bool // the first report (full) is out
	sentAt     time.Time
	// The backfill's (usage_backfill.go): step, its buckets' seconds (0: a minute); until, where it stops counting
	// (the live window's start); seen instead of counted, the replies it counted by a hash (a year of reply ids would
	// be large).
	step  int64
	until time.Time
	seen  map[uint64]struct{}
}

func newUsageMeter() *usageMeter {
	return &usageMeter{files: map[string]*usageFile{}, buckets: map[usageKey]*proto.UsageBucket{}, dirty: map[usageKey]bool{},
		counted: map[string]int64{}}
}

// usagePath is a file usageFiles lists, with the stat that found it in the window (scan reads up to its size) and the
// adapter of the agent it is of.
type usagePath struct {
	path string
	st   os.FileInfo
	ad   usageAdapter
}

func (f usagePath) firstTime(b []byte) time.Time {
	if f.ad.agent() == tokenuse.Agy {
		return firstUsageTime(b, `"created_at":"`)
	}
	return firstUsageTime(b, `"timestamp":"`)
}

// usageFiles lists the files that may hold usage of the window, every adapter's (usageAdapters): Claude Code's
// transcripts, Codex's rollouts and Antigravity's managed exports.
func (n *Node) usageFiles(cutoff time.Time) []usagePath {
	var out []usagePath
	for _, ad := range n.usageAdapters() {
		for _, p := range ad.paths(n, cutoff) {
			if st, err := os.Stat(p); err == nil && st.ModTime().After(cutoff) && n.scopedTranscriptAllows(p) {
				out = append(out, usagePath{p, st, ad})
			}
		}
	}
	return out
}

// meterUsage scans every usageEvery and reports what changed.
func (n *Node) meterUsage(ctx context.Context, stateLoaded <-chan struct{}) {
	// A first full scan cannot be reattributed after offsets and reply IDs are consumed. Do not replace the hub's
	// window until launcher state has loaded successfully (stateReady); a failed first try leaves this waiting until a
	// later try on this connection loads it (reloadState), or the connection ends.
	select {
	case <-ctx.Done():
		return
	case <-stateLoaded:
	}
	if ctx.Err() != nil {
		return
	}
	m := newUsageMeter()
	var agyMeter agyUsageMeter
	t := time.NewTicker(usageEvery)
	defer t.Stop()
	for {
		now := time.Now()
		cutoff := now.Add(-usageWindow)
		// Antigravity's window is summed again on each scan, and the hub overwrites the minutes it stored with it: the
		// window and the files it is read from start at a whole minute, or the oldest one's total would shrink.
		agyCutoff := cutoff.Truncate(time.Minute)
		m.launcherOf = n.usageLauncher()
		files := n.usageFiles(agyCutoff)
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			if f.ad.agent() != tokenuse.Agy && f.st.ModTime().After(cutoff) {
				m.scan(f, cutoff)
			}
		}
		m.prune(cutoff)
		n.flushRuntimeUsage()
		if n.peer != nil {
			if params, ok := m.report(now); ok {
				params["load"], params["cpus"] = loadAverage(), runtime.NumCPU()
				_ = n.peer.Notify("usage", params)
			}
			if n.agyUsageEnabled() {
				if buckets, changed := agyMeter.window(ctx, files, agyCutoff, m.launcherOf); changed {
					_ = n.peer.Notify("usage", proto.UsageReport{Buckets: buckets, Full: true, FileAgents: []string{tokenuse.Agy},
						Load: loadAverage(), CPUs: runtime.NumCPU(), Launchers: true})
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// newUsageFile is the meter's state of a file it reads for the first time, read from off.
func newUsageFile(f usagePath, off int64) *usageFile {
	return &usageFile{info: f.st, session: f.ad.session(f.path), off: off, parser: f.ad.parser()}
}

// scan reads what f gained since the last scan (a file seen for the first time: from about the cutoff), up to the
// size its stat (usageFiles') says; what it gains after that is read on the next sweep.
func (m *usageMeter) scan(f usagePath, cutoff time.Time) {
	uf := m.files[f.path]
	compressed := strings.HasSuffix(f.path, ".jsonl.zst")
	if uf == nil {
		var off int64
		if !compressed {
			off = f.startOffset(cutoff)
		}
		uf = newUsageFile(f, off)
		m.files[f.path] = uf
	} else if !os.SameFile(f.st, uf.info) || f.st.Size() < uf.info.Size() || ((compressed || f.st.Size() == uf.info.Size()) && !f.st.ModTime().Equal(uf.info.ModTime())) {
		*uf = *newUsageFile(f, 0)
	}
	uf.info = f.st
	if f.st.Size() == uf.off {
		return
	}
	fh, err := transcript.OpenStream(f.path)
	if err != nil {
		return
	}
	defer fh.Close()
	var input io.Reader = fh
	if plain, ok := fh.(*os.File); ok {
		input = io.NewSectionReader(plain, uf.off, min(usageMaxRead, f.st.Size()-uf.off))
	}
	n := eachLine(input, func(line []byte) {
		if r, ok := uf.parser.Line(line); ok {
			m.add(uf, r, cutoff)
		}
	})
	uf.off += n
	if compressed {
		uf.off = f.st.Size()
	}
}

// add counts a record of uf's session: a request, or more of the one before it (More). A request before cutoff or
// from the meter's until on is not counted, nor one whose Key was counted already (a copy in another file); a record
// without a Key is counted as it is.
func (m *usageMeter) add(uf *usageFile, r tokenuse.Record, cutoff time.Time) {
	if r.More {
		if !uf.skip {
			m.addTo(uf.at, r.Tokens, false)
		}
		return
	}
	uf.skip = true
	if r.Time.Before(cutoff) || !m.until.IsZero() && !r.Time.Before(m.until) {
		return
	}
	step := m.step
	if step <= 0 {
		step = 60
	}
	minute := r.Time.Unix() / step * step
	if r.Key != "" && m.seen != nil {
		h := fnv.New64a()
		h.Write([]byte(r.Key))
		if _, ok := m.seen[h.Sum64()]; ok {
			return
		}
		m.seen[h.Sum64()] = struct{}{}
	} else if r.Key != "" {
		if _, ok := m.counted[r.Key]; ok {
			return
		}
		m.counted[r.Key] = minute
	}
	model := r.Model
	if model == "" {
		model = "unknown"
	}
	session := uf.session
	if r.Session != "" { // a database's row says its session
		session = r.Session
	}
	launcher := ""
	if m.launcherOf != nil && session != "" {
		launcher = m.launcherOf(r.Agent, session)
	}
	uf.skip, uf.at = false, usageKey{minute, model, launcher, r.Agent}
	m.addTo(uf.at, r.Tokens, true)
}

// addTo adds t to bucket k, and a request with request.
func (m *usageMeter) addTo(k usageKey, t tokenuse.Tokens, request bool) {
	b := m.buckets[k]
	if b == nil {
		b = &proto.UsageBucket{Minute: k.minute, Model: k.model, Launcher: k.launcher, Agent: k.agent}
		m.buckets[k] = b
	}
	b.Input += t.Input
	b.CacheWrite += t.CacheWrite
	b.CacheRead += t.CacheRead
	b.Output += t.Output
	if request {
		b.Requests++
	}
	m.dirty[k] = true
}

func (m *usageMeter) prune(cutoff time.Time) {
	for k := range m.buckets {
		if k.minute < cutoff.Unix()/60*60 {
			delete(m.buckets, k)
			delete(m.dirty, k)
		}
	}
	for r, minute := range m.counted {
		if minute < cutoff.Unix()/60*60 {
			delete(m.counted, r)
		}
	}
	for p, f := range m.files {
		if f.info.ModTime().Before(cutoff) {
			delete(m.files, p)
		}
	}
}

// report returns the "usage" notification: every bucket the first time (full), then the changed ones; nothing when
// nothing changed, except a load update each minute. "launchers": the buckets say their launcher (an older node's
// have none, and the apps cannot filter its usage by launcher).
func (m *usageMeter) report(now time.Time) (map[string]any, bool) {
	full := !m.sent
	if !full && len(m.dirty) == 0 && now.Sub(m.sentAt) < time.Minute {
		return nil, false
	}
	list := []proto.UsageBucket{}
	for k, b := range m.buckets {
		if full || m.dirty[k] {
			list = append(list, *b)
		}
	}
	m.dirty = map[usageKey]bool{}
	m.sent, m.sentAt = true, now
	return map[string]any{"buckets": list, "full": full, "launchers": true}, true
}

// startOffset finds where in a big file the window starts: lines are written in time order, so step back from the
// end until a line is older than the cutoff. Small files are read whole (lines before the cutoff are skipped anyway).
func (f usagePath) startOffset(cutoff time.Time) int64 {
	off, _ := f.startOffsetFrom(cutoff, 4<<20)
	return off
}

// startOffsetFrom is startOffset with files of up to small bytes read whole (the backfill's weeks take less); probed
// is what the search read (the backfill counts it against its rate).
func (p usagePath) startOffsetFrom(cutoff time.Time, small int64) (off, probed int64) {
	size := p.st.Size()
	if size <= small {
		return 0, 0
	}
	f, err := os.Open(p.path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	for step := small; ; step *= 2 {
		pos := size - step
		if pos <= 0 {
			return 0, probed
		}
		nr, _ := f.ReadAt(buf, pos)
		probed += int64(nr)
		chunk := buf[:nr]
		nl := bytes.IndexByte(chunk, '\n')
		if nl < 0 {
			continue // inside a long line: step further back
		}
		if ts := p.firstTime(chunk[nl+1:]); !ts.IsZero() && ts.Before(cutoff) {
			return pos + int64(nl) + 1, probed
		}
	}
}

// firstUsageTime finds the adapter's timestamp in compact JSON without decoding a batch of lines.
func firstUsageTime(b []byte, field string) time.Time {
	i := bytes.Index(b, []byte(field))
	if i < 0 {
		return time.Time{}
	}
	rest := b[i+len(field):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, string(rest[:j]))
	return t
}

// loadAverage is the 1-minute load average (0 when unknown). It uses sysmon's kernel read: the old path ran
// `sysctl -n vm.loadavg` and parsed its text, which under a decimal-comma locale (de_DE, fr_FR) made ParseFloat
// fail and the usage notification report a load of 0.
func loadAverage() float64 { return sysmon.LoadAverage() }
