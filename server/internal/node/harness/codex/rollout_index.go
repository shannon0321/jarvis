package codex

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"golang.org/x/sync/singleflight"
)

// RolloutWindow is the activity span included in the recent-session inventory.
const RolloutWindow = 14 * 24 * time.Hour

// Rollout is one file and its observed native thread metadata.
type Rollout struct {
	ID      string
	Path    string
	ModTime time.Time
	RolloutMeta
}

// rolloutCache is one rollout home's scan (Codex: ~/.codex, a compatible CLI: the CLI-specific data directory — the same layout).
type rolloutCache struct {
	flight   singleflight.Group
	epoch    uint64
	days     map[string]Day
	at       time.Time
	rollouts []Rollout
	segments []Rollout     // every file of rollouts', a continued thread's older segments too (rolloutSegments)
	older    []rolloutFile // days before the window, listed once a minute
	olderAt  time.Time
	// misses are the ids rolloutPath globbed for and found nowhere: a thread with no rollout (an app-server thread that
	// never wrote one, an App chat whose rollout Codex compressed to .jsonl.zst or deleted) was globbed across all of
	// history every second. A miss holds while the directories a new rollout appears in (missDirs) are unchanged; when
	// they changed, while no rollout name in them has the thread's id (recentNames). A rollout put into an older day
	// directory is seen when rollouts lists the older days again (a minute), which lets that thread's miss go.
	misses map[string]rolloutMiss
	// hits are the paths rolloutPath found for an id with that missLook's stamp. Their file and header are checked again
	// on every call; a recentNames look without the id or the next older-day relist keeps the hit from going stale.
	hits map[string]rolloutHit
	// recentNames are the rollout names in missDirs when their missStamp was recentStamp ("\n" after each name): listed
	// again only when a directory changes.
	recentNames string
	recentStamp []int64
	relistedAt  time.Time         // when the look of the last relistMisses was taken
	metas       map[string]Header // path → its session_meta (never changes once written); gone paths leave it once a minute
	titles      Titles
}

// RolloutIndex owns the recent inventory and point lookups for each physical home.
type RolloutIndex struct {
	mu       sync.Mutex
	byHome   map[string]*rolloutCache
	now      func() time.Time
	physical func(string) string
	glob     func(string) []string
}

func NewRolloutIndex(now func() time.Time, physical func(string) string, glob func(string) []string) *RolloutIndex {
	return &RolloutIndex{now: now, physical: physical, glob: glob, byHome: make(map[string]*rolloutCache)}
}

// HasHome reports whether the index has observed this home.
func (x *RolloutIndex) HasHome(home string) bool {
	home = x.physical(home)
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.byHome[home] != nil
}

// Invalidate refreshes the recent inventory and, when older is true, relists historical paths too.
func (x *RolloutIndex) Invalidate(home string, older bool) {
	home = x.physical(home)
	x.mu.Lock()
	defer x.mu.Unlock()
	if c := x.byHome[home]; c != nil {
		c.epoch++
		c.at = time.Time{}
		if older {
			c.olderAt = time.Time{}
		}
	}
}

// rolloutFile is a rollout's path and the thread id its name ends in.
type rolloutFile struct {
	path string
	id   string
}

// cacheFor requires a physical home. Resolve aliases before taking the index lock.
func (x *RolloutIndex) cacheFor(home string) *rolloutCache {
	c := x.byHome[home]
	if c == nil {
		c = &rolloutCache{metas: map[string]Header{}}
		x.byHome[home] = c
	}
	return c
}

// List returns a home's rollouts written in the last two weeks, newest first; cached for 5s. A rollout lives in the
// directory of the day its thread started (<home>/sessions/YYYY/MM/DD) and grows there for as long as the thread is
// resumed: one started six weeks earlier and in use every day was not found at all (2026-10-31), so the older days
// are listed too, once a minute, and kept when written lately. Every older rollout is still looked at on each refresh,
// so a thread resumed after weeks shows within 5 seconds.
func (x *RolloutIndex) List(home string) []Rollout {
	return x.physicalRollouts(x.physical(home))
}

func (x *RolloutIndex) physicalRollouts(home string) []Rollout {
	x.mu.Lock()
	c := x.cacheFor(home)
	x.mu.Unlock()
	for {
		result, _, _ := c.flight.Do("list", func() (any, error) {
			now := x.now()
			x.mu.Lock()
			if now.Sub(c.at) < 5*time.Second {
				out := c.rollouts
				x.mu.Unlock()
				return out, nil
			}
			epoch := c.epoch
			prior, older, olderAt := c.days, c.older, c.olderAt
			metas := maps.Clone(c.metas)
			x.mu.Unlock()
			dirs := missDirs(home, now)
			refresh := now.Sub(olderAt) > time.Minute || prior[dirs[0]].Path == ""
			var look *missLook
			var all []string
			if refresh {
				look = x.newMissLook(home)
				all = AllRolloutPaths(home)
				older = nil
				for _, path := range all {
					if id := RolloutID(path); id != "" && !slices.Contains(dirs, filepath.Dir(path)) {
						older = append(older, rolloutFile{path, id})
					}
				}
				olderAt = now
			}
			days := make(map[string]Day, len(dirs))
			var files []rolloutFile
			for _, dir := range dirs {
				day := prior[dir].List(dir, refresh)
				days[dir] = day
				for _, path := range day.Paths {
					if id := RolloutID(path); id != "" {
						files = append(files, rolloutFile{path, id})
					}
				}
			}
			firstOlder := len(files)
			files = append(files, older...)
			var out []Rollout
			for i, f := range files {
				st, err := os.Stat(f.path)
				if err != nil || ((i >= firstOlder || filepath.Dir(f.path) == dirs[len(dirs)-1]) && now.Sub(st.ModTime()) > RolloutWindow) {
					continue
				}
				header := metas[f.path].Read(f.path, st)
				if header.Info != nil {
					metas[f.path] = header
				}
				if id := header.ID(f.path, f.id); id != "" {
					out = append(out, Rollout{id, f.path, st.ModTime(), header.RolloutMeta})
				}
			}
			sort.Slice(out, func(i, j int) bool {
				if out[i].ModTime.Equal(out[j].ModTime) {
					return out[i].Path > out[j].Path
				}
				return out[i].ModTime.After(out[j].ModTime)
			})
			// A continuation is another physical rollout for the same logical thread. As with resumed
			// transcript copies, follow its newest file; do not advertise each segment as a new session.
			segments := slices.Clone(out)
			seen := map[string]bool{}
			unique := out[:0]
			for _, entry := range out {
				if !seen[entry.ID] {
					seen[entry.ID] = true
					unique = append(unique, entry)
				}
			}
			out = unique
			x.mu.Lock()
			defer x.mu.Unlock()
			if c.epoch != epoch {
				return nil, nil
			}
			c.segments, c.rollouts, c.at = segments, out, now
			c.days, c.older, c.olderAt, c.metas = days, older, olderAt, metas
			if refresh {
				c.relistMisses(all, look)
				c.pruneMetas(files[:firstOlder])
			}
			return out, nil
		})
		if result != nil {
			return result.([]Rollout)
		}
	}
}

// Segments returns every rollout file rollouts lists (written in the last two weeks), each segment of a continued
// thread too, newest first: the token usage meter reads them all (usage_adapters.go), the session list a thread's
// newest.
func (x *RolloutIndex) Segments(home string) []Rollout {
	home = x.physical(home)
	x.physicalRollouts(home)
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.cacheFor(home).segments)
}

// pruneMetas keeps the session_meta of the rollouts just listed (recent and older), so a deleted or moved rollout
// does not stay for the life of the node. Into a new map: deleting from a map never gives its memory back.
func (c *rolloutCache) pruneMetas(recent []rolloutFile) {
	metas := make(map[string]Header, min(len(c.metas), len(recent)+len(c.older)))
	for _, list := range [][]rolloutFile{recent, c.older} {
		for _, f := range list {
			if m, ok := c.metas[f.path]; ok {
				metas[f.path] = m
			}
		}
	}
	c.metas = metas
}

// Meta returns a rollout's session_meta, read once it is all written (rollouts older than the scan window are read on
// demand).
func (x *RolloutIndex) Meta(home, path string) RolloutMeta {
	home = x.physical(home)
	if !strings.HasPrefix(path, home+string(filepath.Separator)) {
		path = x.physical(path)
	}
	x.mu.Lock()
	m, ok := x.cacheFor(home).metas[path]
	x.mu.Unlock()
	st, err := os.Stat(path)
	if err != nil {
		return RolloutMeta{}
	}
	if !ok || !m.Matches(st) {
		m = m.Read(path, st)
		if m.Info != nil {
			x.mu.Lock()
			x.cacheFor(home).metas[path] = m
			x.mu.Unlock()
		}
	}
	return m.RolloutMeta
}

// ThreadID uses the header as the authority; the filename is a fallback while a header is incomplete.
func (x *RolloutIndex) ThreadID(home, path string) string {
	if id := x.Meta(home, path).ThreadID; id != "" {
		return id
	}
	if id := RolloutID(path); id != "" {
		base := filepath.Base(path)
		if strings.HasSuffix(base, id+".jsonl") || strings.HasSuffix(base, id+".jsonl.zst") {
			return id
		}
	}
	return ""
}

// MainThread maps a subagent's thread to the conversation it belongs to; any other thread maps to itself.
func (x *RolloutIndex) MainThread(home, id string) string {
	p := x.Path(home, id)
	if p == "" {
		return id
	}
	if m := x.Meta(home, p); m.Subagent && m.Root != "" && x.Path(home, m.Root) != "" {
		return m.Root
	}
	return id
}

// Path finds a session's rollout under a home by id.
func (x *RolloutIndex) Path(home, id string) string { return x.PathIn(home, id, nil) }

// PathIn finds a rollout with the look at the directories a miss depends on (missLook) taken once per home in a
// list pass: the list asks for every thread with no rollout each second, most of them twice.
func (x *RolloutIndex) PathIn(home, id string, pass *RolloutLookup) string {
	home = x.Physical(home, pass)
	for _, r := range x.physicalRollouts(home) {
		if r.ID == id && filemeta.Exists(r.Path) {
			return r.Path
		}
	}
	if !nodeclient.ValidSessionID(id) {
		return ""
	}
	look := x.look(home, pass)
	x.mu.Lock()
	c := x.cacheFor(home)
	hit, hitOK := c.hits[id]
	missed, ok := c.misses[id]
	if ok && look.at.Sub(missed.asked) > missAskedEvery {
		missed.asked = look.at
		c.misses[id] = missed
	}
	x.mu.Unlock()
	if hitOK {
		var matches []string
		if slices.Equal(dirStamps(hit.dirs), hit.dirStamp) {
			matches = x.rolloutMatches(home, id, hit.paths)
		}
		if len(matches) > 0 {
			if slices.Equal(hit.stamp, look.stamp) {
				return filemeta.NewestFirst(matches)[0]
			}
			// Another thread's recent rollout does not invalidate this one. A name for this thread may be its move or
			// continuation: look across history again, as the original lookup did.
			if !strings.Contains(look.recentNames(), "-"+id) {
				look.keepHit(id, matches)
				return filemeta.NewestFirst(matches)[0]
			}
		}
	}
	if ok && slices.Equal(missed.stamp, look.stamp) {
		return ""
	}
	// A directory changed since the miss, but no rollout name in them has this id: no glob across all of history (each
	// new rollout made every thread with none glob it again, 528 of them for 14 s of CPU).
	if ok && !strings.Contains(look.recentNames(), "-"+id) {
		look.keepMiss(id)
		return ""
	}
	matches := x.glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+"*.jsonl"))
	matches = slices.DeleteFunc(matches, func(path string) bool { return x.ThreadID(home, path) != id })
	if len(matches) == 0 {
		matches = x.glob(filepath.Join(home, "archived_sessions", "rollout-*-"+id+"*.jsonl"))
		matches = slices.DeleteFunc(matches, func(path string) bool { return x.ThreadID(home, path) != id })
	}
	if len(matches) == 0 {
		// A rollout moved between the two globs (unarchived from archived_sessions into an older day) is in neither.
		// The move changed a directory the look stamped: no miss on this look, so the next one globs again.
		if slices.Equal(dirStamps(look.dirs), look.stamp) {
			look.keepMiss(id)
		}
		return ""
	}
	look.keepHit(id, matches)
	return filemeta.NewestFirst(matches)[0]
}

// rolloutMatches revalidates cached paths without holding the index lock: rolloutThreadID's metadata cache takes
// that lock itself. A vanished file or a header that no longer names id is not a hit, and forces a fresh glob.
func (x *RolloutIndex) rolloutMatches(home, id string, paths []string) []string {
	matches := make([]string, 0, len(paths))
	for _, path := range paths {
		if filemeta.Exists(path) && x.ThreadID(home, path) == id {
			matches = append(matches, path)
		}
	}
	return matches
}

// rolloutMiss is a thread rolloutPath found no rollout of: the missStamp it holds for, and when it was last asked about
// (to within missAskedEvery). One not asked about for missKeptFor is let go when the older days are listed, so the
// misses kept are those of threads still asked about.
type rolloutMiss struct {
	stamp []int64
	asked time.Time
}

// rolloutHit is a thread's matching paths at one missLook. Unlike a miss it is checked against the files on every call;
// several continuation segments stay together so newestFirst still picks among all of them. Their parent directories'
// stamps notice a new segment in the same old day directory immediately, without waiting for the minute listing.
type rolloutHit struct {
	paths    []string
	dirs     []string
	stamp    []int64
	dirStamp []int64
}

const (
	missAskedEvery = 10 * time.Second
	missKeptFor    = 2 * time.Minute
)

// missLook is one look at the directories a new rollout appears in (missDirs): their missStamp, when it was taken and,
// once asked for, the rollout names in them.
type missLook struct {
	index *RolloutIndex
	home  string
	at    time.Time
	dirs  []string
	stamp []int64
	names *string
}

func (x *RolloutIndex) newMissLook(home string) *missLook {
	now := x.now()
	dirs := missDirs(home, now)
	return &missLook{index: x, home: home, at: now, dirs: dirs, stamp: dirStamps(dirs)}
}

// settled: no directory changed in the second before the look. One changed within it may change again within its
// mtime's granularity (a coarse clock tick) without its mtime moving, so nothing seen then is kept for later looks.
func (l *missLook) settled() bool { return slices.Max(l.stamp) < l.at.Add(-time.Second).UnixNano() }

// relistedSince: a listing of every directory of home (relistMisses) began after at.
func (x *RolloutIndex) relistedSince(home string, at time.Time) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cacheFor(home).relistedAt.After(at)
}

// keepHit records the paths found for id as of the look, under the same settled and relist safeguards as a miss. A hit
// and a miss for one id cannot coexist. The older-day listing lets every hit go: it may name a continuation the hit did
// not have, and the next lookup reads the current set once.
func (l *missLook) keepHit(id string, paths []string) {
	x := l.index
	if !l.settled() {
		return
	}
	dirs := rolloutMatchDirs(paths)
	dirStamp := dirStamps(dirs)
	if slices.Max(dirStamp) >= l.at.Add(-time.Second).UnixNano() {
		return // a segment was added or moved in the old directory just now: the next look checks it again
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	c := x.cacheFor(l.home)
	if c.relistedAt.After(l.at) {
		return
	}
	if c.hits == nil {
		c.hits = map[string]rolloutHit{}
	}
	delete(c.misses, id)
	c.hits[id] = rolloutHit{paths: slices.Clone(paths), dirs: dirs, stamp: slices.Clone(l.stamp), dirStamp: dirStamp}
}

func rolloutMatchDirs(paths []string) []string {
	dirs := make([]string, 0, len(paths))
	for _, path := range paths {
		if dir := filepath.Dir(path); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// keepMiss records that id has no rollout as of the look, unless it is not settled, or a listing of every directory
// began after it: that listing knows more, and may just have let this miss go for a rollout written meanwhile into an
// older day. The next look decides then.
func (l *missLook) keepMiss(id string) {
	x := l.index
	if !l.settled() {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	c := x.cacheFor(l.home)
	if c.relistedAt.After(l.at) {
		return
	}
	if c.misses == nil {
		c.misses = map[string]rolloutMiss{}
	}
	delete(c.hits, id)
	asked := l.at
	if m, ok := c.misses[id]; ok && m.asked.After(asked) {
		asked = m.asked
	}
	c.misses[id] = rolloutMiss{stamp: l.stamp, asked: asked}
}

// recentNames are the rollout names in the look's directories, "\n" after each: listed once per look, and kept for
// later looks while the directories stay as they were when the look was settled. A name with "-<id>" in it may be the
// thread's rollout, which only rolloutPath's glob and the rollout's header tell; a name without it is not.
func (l *missLook) recentNames() string {
	x := l.index
	if l.names != nil {
		return *l.names
	}
	x.mu.Lock()
	c := x.cacheFor(l.home)
	names, ok := c.recentNames, c.recentStamp != nil && slices.Equal(c.recentStamp, l.stamp)
	x.mu.Unlock()
	if !ok {
		var paths []string
		for _, dir := range l.dirs {
			found := x.glob(filepath.Join(dir, "rollout-*.jsonl"))
			paths = append(paths, found...)
		}
		names = rolloutNames(paths)
		// Kept only when no directory changed while they were listed: a rollout moved between two of them meanwhile
		// may be in neither list.
		if l.settled() && slices.Equal(dirStamps(l.dirs), l.stamp) {
			x.mu.Lock()
			c.recentNames, c.recentStamp = names, l.stamp
			x.mu.Unlock()
		}
	}
	l.names = &names
	return names
}

func rolloutNames(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString(filepath.Base(p))
		b.WriteByte('\n')
	}
	return b.String()
}

// relistMisses checks the misses against every rollout on disk (all, listed after look was taken). A thread whose id
// is in no name has no rollout anywhere: its miss holds, from now on for look's stamp when look is settled. One whose
// id is in a name is let go, to be globbed (and the rollout's header read) at its next look, and so is one not asked
// about for missKeptFor. Every hit is let go too: this listing may name a continuation it did not have. Into a new map
// for the misses: deleting from a map never gives its memory back.
func (c *rolloutCache) relistMisses(all []string, look *missLook) {
	c.relistedAt = look.at
	clear(c.hits)
	if len(c.misses) == 0 {
		return
	}
	names := rolloutNames(all)
	settled := look.settled()
	kept := make(map[string]rolloutMiss, len(c.misses))
	for id, m := range c.misses {
		switch {
		case look.at.Sub(m.asked) > missKeptFor || strings.Contains(names, "-"+id):
		case settled:
			kept[id] = rolloutMiss{stamp: look.stamp, asked: m.asked}
		default:
			kept[id] = m
		}
	}
	c.misses = kept
}

// missDirs are the directories a new rollout appears in: the day directories of the window, where a thread's rollout
// is created, and archived_sessions, where an archived one moves.
func missDirs(home string, now time.Time) []string {
	days := int(RolloutWindow / (24 * time.Hour))
	out := make([]string, 0, days+2)
	for d := 0; d <= days; d++ {
		day := now.AddDate(0, 0, -d)
		out = append(out, filepath.Join(home, "sessions", day.Format("2006"), day.Format("01"), day.Format("02")))
	}
	return append(out, filepath.Join(home, "archived_sessions"))
}

// MissStamp reports when the directories a new rollout appears in (missDirs) were last changed (0: not there). A file
// created or moved into one changes its mtime.
func (x *RolloutIndex) MissStamp(home string) []int64 { return dirStamps(missDirs(home, x.now())) }

func dirStamps(dirs []string) []int64 {
	out := make([]int64, len(dirs))
	for i, dir := range dirs {
		out[i] = dirStamp(dir)
	}
	return out
}

func dirStamp(dir string) int64 {
	st, err := os.Stat(dir)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

// ParsePaneTitle is the thread's name in a Codex pane's title ("<name> | <directory>"; either part may be cut short
// with "..."), and a test for a name in the index that it could be. ok is false when the title carries no name.
func ParsePaneTitle(title string) (name string, match func(string) bool, ok bool) {
	i := strings.LastIndex(title, " | ")
	if i <= 0 {
		return "", nil, false
	}
	name = strings.TrimSpace(title[:i])
	// Codex adds this state prefix while a question is open; it is not part of the thread's name.
	name = strings.TrimPrefix(name, "[ . ] Action Required | ")
	name = strings.TrimPrefix(name, "[ ! ] Action Required | ")
	cut := strings.TrimSuffix(strings.TrimSuffix(name, "..."), "…")
	return name, func(t string) bool { return t == name || (cut != name && strings.HasPrefix(t, cut)) }, true
}

// Title returns the name the agent gave the thread (<home>/session_index.jsonl, last entry wins); re-read on change.
func (x *RolloutIndex) Title(home, id string) string {
	return x.titles(home).Current[id]
}

func (x *RolloutIndex) FormerlyNamed(home, id string, match func(string) bool) bool {
	return slices.ContainsFunc(x.titles(home).Former[id], match)
}

func (x *RolloutIndex) Named(home string, match func(string) bool) []string {
	var out []string
	for id, t := range x.titles(home).Current {
		if match(t) {
			out = append(out, id)
		}
	}
	return out
}

func (x *RolloutIndex) titles(home string) Names {
	home = x.physical(home)
	x.mu.Lock()
	c := x.cacheFor(home)
	x.mu.Unlock()
	return c.titles.Read(filepath.Join(home, "session_index.jsonl"))
}

// RolloutLookup reuses physical homes and directory observations during one inventory pass.
// Its zero value is ready for use by a single caller.
type RolloutLookup struct {
	homes map[string]string
	looks map[string]*missLook
}

func (x *RolloutIndex) Physical(home string, pass *RolloutLookup) string {
	if pass == nil {
		return x.physical(home)
	}
	if physical, ok := pass.homes[home]; ok {
		return physical
	}
	if pass.homes == nil {
		pass.homes = make(map[string]string)
	}
	physical := x.physical(home)
	pass.homes[home] = physical
	return physical
}

func (x *RolloutIndex) look(home string, pass *RolloutLookup) *missLook {
	if pass == nil {
		return x.newMissLook(home)
	}
	look := pass.looks[home]
	if look == nil || x.now().Sub(look.at) > time.Second || x.relistedSince(home, look.at) {
		look = x.newMissLook(home)
		if pass.looks == nil {
			pass.looks = make(map[string]*missLook)
		}
		pass.looks[home] = look
	}
	return look
}
