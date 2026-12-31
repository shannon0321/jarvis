// Package agy reads Antigravity brain exports and projects them onto Persona's turn model.
package agy

import (
	"bufio"
	"container/list"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
	"golang.org/x/sync/singleflight"
)

const (
	TranscriptPath        = ".system_generated/logs/transcript_full.jsonl"
	CompactTranscriptPath = ".system_generated/logs/transcript.jsonl"
)

var conversationID = lazyre.New(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Ref names a native conversation under a data root chosen by the node, never supplied by the runtime.
type Ref struct {
	Root, Conversation string
}

func (r Ref) open() (*os.Root, error) {
	if r.Root == "" || !conversationID.MatchString(r.Conversation) {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(r.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	path := filepath.Join("brain", r.Conversation)
	entry, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, os.ErrNotExist
	}
	brain, err := root.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := brain.Stat(".")
	if err != nil || !os.SameFile(entry, info) {
		brain.Close()
		return nil, os.ErrNotExist
	}
	return brain, nil
}

type Clock interface{ Now() time.Time }

type Dependencies struct {
	Logf             func(string, ...any)
	Clock            Clock
	OnUnhandledEvent func(UnhandledEvent)
}

type Reader struct {
	logf             func(string, ...any)
	clock            Clock
	onUnhandledEvent func(UnhandledEvent)
	sweep            *time.Timer // trims idle generations when nothing reads (reader_budget.go)
	loads            singleflight.Group
	rows             map[Ref]*list.Element
	rowOrder         list.List
	rowBytes         int64
	mu               sync.Mutex
	cache            map[Ref]*list.Element
	lru              list.List
	watched          map[Ref]*watchMark // the conversations WatchChanges watches now
	presence         presences
}

func New(deps Dependencies) *Reader {
	return &Reader{logf: deps.Logf, clock: deps.Clock, onUnhandledEvent: deps.OnUnhandledEvent, cache: make(map[Ref]*list.Element),
		rows: make(map[Ref]*list.Element), watched: make(map[Ref]*watchMark)}
}

func (ref Ref) Valid() bool {
	brain, err := ref.open()
	if err != nil {
		return false
	}
	brain.Close()
	return true
}

// Projection is immutable and shared by every page and watch of a generation.
// Callers must not mutate returned items or the data they reference.
type Projection struct {
	rowOnly            bool
	unhandled          []projectedUnhandled
	token, turnError   string
	turnErrorAfterWork bool
	fallbackTimes      bool
	summary            string
	summarySeq         int
	lastText           string
	doing              string // what the latest tool call does, while no words and no input came after it (Session.Activity)
	doingAt            time.Time
	lastStepAt         time.Time
	seq                int
	items              []proto.Item
	workItems          []proto.Item
	usage              agyTranscriptUsage
	row                turnmodel.Snapshot
	timerIDs           map[string]bool
	outputs            projectionIndex[string, int]
	media              map[string]agyMedia
	stepHashes         projectionIndex[int, [32]byte]
	appendDelta        projectionDelta
	source             Ref
	file               os.FileInfo
	compactFile        os.FileInfo
	rev                int64
	kind               Kind
	invokesChild       bool
	children           map[string]bool
	firstAt            time.Time
	fullInput          agyStep
	mapping            *stepMapping
	turns              projectionTurns
	appendLease        *atomic.Bool
}

type projectionDelta struct {
	previousRevision int64
	previousSeq      int
	changed          []int
}

type projectedUnhandled struct {
	id    string
	event UnhandledEvent
}

func (h *Projection) History() string     { return h.token }
func (h *Projection) Seq() int            { return h.seq }
func (h *Projection) Items() []proto.Item { return slices.Clip(h.items) }
func (h *Projection) LastText() string    { return h.lastText }
func (h *Projection) ModTime() time.Time {
	if h.file == nil {
		return time.Time{}
	}
	return h.file.ModTime()
}

// Follows reports whether h can supply send evidence after before's native cursor.
func (h *Projection) Follows(before *Projection) bool {
	if before.file == nil {
		return true
	}
	follows := func(file os.FileInfo) bool {
		return file != nil && os.SameFile(file, before.file) && file.Size() >= before.file.Size()
	}
	return h.source == before.source && h.seq >= before.seq && (follows(h.file) || follows(h.compactFile))
}

func (h *Projection) WithItems(items []proto.Item) *Projection {
	copy := *h
	copy.items = items
	return &copy
}

// Updates returns changed items at or before since on the same history, such as finished running calls.
func (h *Projection) Updates(previous *Projection, since int) []proto.Item {
	if previous == nil || previous.token != h.token || previous == h {
		return nil
	}
	var out []proto.Item
	if h.appendDelta.previousRevision != 0 && h.appendDelta.previousRevision == previous.rev {
		for _, seq := range h.appendDelta.changed {
			if seq > since {
				break
			}
			out = append(out, h.items[agyIndex(h.items, seq):AfterIndex(h.items, seq)]...)
		}
		return out
	}
	for _, it := range h.items[:AfterIndex(h.items, since)] {
		a, ok := h.stepHashes.get(it.Seq, uint64(it.Seq))
		b, _ := previous.stepHashes.get(it.Seq, uint64(it.Seq))
		if ok && a != b {
			out = append(out, it)
		}
	}
	return out
}

func (r *Reader) Placeholder(id, text string) *Projection {
	return &Projection{token: "agy-pane:" + id, seq: 1, items: []proto.Item{{
		ID: "agy#0", Seq: 1, Role: "system", Kind: proto.KindNotice, Text: text, TS: r.clock.Now().UTC(),
		Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeRuntimeError,
			Severity: proto.NoticeSeverityWarning, Args: map[string]string{"reason": "transcript_unlinked"}}},
	}}}
}

func empty(ref Ref) *Projection {
	return &Projection{token: "agy-native-v1:" + ref.Conversation, source: ref, appendLease: new(atomic.Bool)}
}

type generation struct {
	ref           Ref
	full, compact nativeExport

	overlayFile os.FileInfo
	overlay     overlay
	inputFile   os.FileInfo
	inputs      map[int]ClientInput
	fork        *atomic.Bool // the parent projection's append lease also identifies its snapshot
	effective   []agyStep
	projection  *Projection
	summary     *Projection
	bytes       int64
	used        time.Time // last read, protected by Reader.mu
}

type nativeExport struct {
	file        os.FileInfo
	length      int64 // Complete lines; an unfinished line is read again once the file grows.
	samples     uint64
	fold        agyFold
	rev         agyRevision
	appendLease *atomic.Bool
}

func (r *Reader) current(ref Ref) (*generation, *watchMark) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.cache[ref]; e != nil {
		r.lru.MoveToFront(e)
		g := e.Value.(*generation)
		g.used = r.now()
		return g, r.watched[ref]
	}
	return nil, r.watched[ref]
}

// commit fences both the cached generation and the watch that owns its body retention.
func (r *Reader) commit(ref Ref, before, next *generation, mark *watchMark) bool {
	next.bytes = next.retainedBytes()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.cache[ref]
	if next.projection.rowOnly {
		if e != nil {
			return false
		}
		e = r.rows[ref]
	}
	if r.watched[ref] != mark || e == nil && before != nil || e != nil && e.Value != before {
		return false
	}
	r.publishRowLocked(next)
	if next.projection.rowOnly {
		return true
	}
	now := r.now()
	next.used = now
	if e != nil {
		e.Value = next
		r.lru.MoveToFront(e)
	} else {
		r.cache[ref] = r.lru.PushFront(next)
	}
	r.trimLocked(now)
	return true
}

// End a watch without losing the revision or altering a snapshot in use by another read.
func (g *generation) withoutBodies() *generation {
	next := *g
	for _, export := range []*nativeExport{&next.full, &next.compact} {
		export.fold.steps = copyWithoutBodies(export.fold.steps)
		export.appendLease = new(atomic.Bool)
	}
	next.effective = copyWithoutBodies(g.effective)
	next.bytes = next.retainedBytes()
	return &next
}

func copyWithoutBodies(steps []agyStep) []agyStep {
	steps = slices.Clone(steps)
	stripSettledSteps(steps)
	return steps
}

func sameFile(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func regularStat(brain *os.Root, path string) (os.FileInfo, error) {
	info, err := brain.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil, nil
	}
	return info, err
}

type readKind uint8

const (
	readSnapshot readKind = iota
	readPoll
	readSummary
)

// Read shares the latest observed snapshot. Fork traversal stays inside readChain
// so readers following a cycle cannot wait for each other's top-level request.
func (r *Reader) Read(ref Ref) (*Projection, error) {
	p, err, _ := r.loads.Do(ref.Root+"\x00"+ref.Conversation, func() (any, error) {
		return r.read(ref, readSnapshot)
	})
	return p.(*Projection), err
}

// Poll verifies the export at the time of the poll. Both an in-flight Read
// and the last directory notification can predate a completed write.
func (r *Reader) Poll(ref Ref) (*Projection, error) {
	return r.read(ref, readPoll)
}

func (r *Reader) read(ref Ref, kind readKind) (*Projection, error) {
	result, err := r.readChain(ref, nil, kind)
	if result.generation == nil {
		return empty(ref), err
	}
	if kind == readSummary {
		return result.summary, err
	}
	return result.projection, err
}

// A fork keeps its parent's identity in the cache. It borrows the parent and
// ancestors only for the duration of a read.
type readResult struct {
	*generation
	parent *readResult
}

func (r *Reader) readChain(ref Ref, chain []Ref, kind readKind) (readResult, error) {
	if len(chain) >= 16 || slices.Contains(chain, ref) {
		return readResult{}, os.ErrInvalid
	}
	for range 4 {
		var row *generation
		if kind == readSummary {
			row = r.summaryRow(ref)
			if row.unchanged(nil, 0, kind) {
				return readResult{generation: row}, nil
			}
		}
		before, mark := r.current(ref)
		var seen uint64
		if mark != nil {
			seen = mark.changes.Load()
		}
		result := readResult{generation: before}
		var err error
		if !before.unchanged(mark, seen, kind) {
			rowOnly := kind == readSummary && before == nil
			if rowOnly {
				before = row
			}
			result, err = r.readOnce(ref, chain, before, mark, rowOnly)
		}
		if !errors.Is(err, errChanged) {
			// A delayed notification can describe a write the poll already read.
			if err == nil && result.generation != nil && !result.projection.rowOnly && mark != nil {
				mark.read.Store(seen)
			}
			return result, err
		}
	}
	return readResult{}, errChanged
}

func (r *Reader) readOnce(ref Ref, chain []Ref, before *generation, mark *watchMark, rowOnly bool) (readResult, error) {
	brain, err := ref.open()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return readResult{}, nil
		}
		return readResult{}, err
	}
	defer brain.Close()
	full, err := readNativeExport(brain, ref.Conversation, TranscriptPath, before, false)
	if err != nil {
		return readResult{}, err
	}
	compact, err := readNativeExport(brain, ref.Conversation, CompactTranscriptPath, before, true)
	if err != nil {
		return readResult{}, err
	}
	if rowOnly {
		// Detached summaries report the cold history identity. Rewrite identity belongs to detail generations.
		full.rev.rewrite, compact.rev.rewrite = "", ""
	}
	ovFile, _ := regularStat(brain, overlayPath)
	inputFile, _ := regularStat(brain, inputPath)
	next := &generation{ref: ref, full: full, compact: compact, overlayFile: ovFile, inputFile: inputFile}
	startingWatch := !rowOnly && mark != nil && mark.read.Load() == 0
	unchanged := before != nil && sameFile(full.file, before.full.file) && sameFile(compact.file, before.compact.file)
	hasSidecars := before != nil && before.projection.appendLease != nil
	sameOverlay := hasSidecars && sameFile(ovFile, before.overlayFile)
	sameInputs := hasSidecars && sameFile(inputFile, before.inputFile)
	if sameInputs {
		next.inputs = before.inputs
	} else if inputFile != nil {
		next.inputs, _ = readClientInputs(brain)
	}
	if sameOverlay {
		next.overlay = before.overlay
	} else if ovFile != nil {
		next.overlay = readOverlay(brain, ovFile)
	}
	ov := next.overlay
	if !startingWatch && unchanged && sameOverlay && sameInputs && ov.Fork == nil && before.fork == nil {
		return readResult{generation: before}, nil
	}
	steps, rev, info := reconcileExports(full, compact)
	result := readResult{generation: next}
	if ov.Fork != nil && len(steps) == 0 {
		source := Ref{ref.Root, ov.Fork.Source}
		parent, err := r.readChain(source, append(chain, ref), readSnapshot)
		if errors.Is(err, errChanged) {
			return readResult{}, err
		}
		if parent.generation != nil {
			result.parent = &parent
			next.fork = parent.projection.appendLease
		}
	}
	sameSnapshot := unchanged && sameOverlay && sameInputs && next.fork == before.fork
	if !startingWatch && sameSnapshot {
		result.generation = before
		return result, nil
	}
	source, sourceInfo := ref, info
	kind := classify(steps, info)
	parent := result.parent
	if parent != nil && len(parent.effective) > 0 {
		source = parent.projection.source
		sourceInfo = parent.projection.file
		steps, err = result.forkPrefix()
		if err != nil {
			return readResult{}, err
		}
	}
	forked := next.fork != nil && len(steps) > 0
	effective, ovHash := next.overlaySteps(steps, forked)
	next.effective = effective
	h := empty(ref)
	h.rowOnly = rowOnly
	h.source, h.file = source, sourceInfo
	if source == ref {
		h.compactFile = compact.file
		if full.file != nil {
			h.file = full.file
		}
	}
	h.kind = kind
	fallback := time.Time{}
	if sourceInfo != nil {
		fallback = sourceInfo.ModTime().UTC()
	}
	if rev.branch != "" || rev.native != "" || rev.rewrite != "" {
		h.token += ":" + rev.branch + ":" + rev.native + ":" + rev.rewrite
	}
	if ovHash != "" {
		h.token += ":overlay:" + ovHash
		if forked {
			h.token += ":" + agyDigest(parent.projection.token)
		}
	}
	if info != nil || ovHash != "" || before != nil && before.projection.rev != 0 {
		// Also distinct from old companion step counts. The durable store rejects a decreasing
		// revision within one history, so do not use a hash or a file size for this clock.
		micros := fallback.UnixMicro()
		if full.file != nil {
			micros = max(micros, full.file.ModTime().UnixMicro())
		}
		if compact.file != nil {
			micros = max(micros, compact.file.ModTime().UnixMicro())
		}
		if ovFile != nil {
			micros = max(micros, ovFile.ModTime().UnixMicro())
		}
		if inputFile != nil {
			micros = max(micros, inputFile.ModTime().UnixMicro())
		}
		h.rev = (1 << 51) + max(0, micros)
		if sameSnapshot {
			h.rev = before.projection.rev
		} else if before != nil && before.projection.token == h.token {
			h.rev = max(h.rev, before.projection.rev+1)
		}
	}
	start := 0
	if before != nil && !startingWatch && before.projection.mapping != nil && before.projection.token == h.token && before.projection.kind == h.kind &&
		next.fork == nil && !before.projection.fallbackTimes && (!rowOnly || sameOverlay && sameInputs) &&
		(canAppendSteps(before.effective, next.effective) || rowOnly && slices.EqualFunc(before.effective, next.effective, sameFoldedBody)) {
		start = len(before.effective)
		h.continueProjection(before.projection)
		h.row, h.timerIDs = before.projection.row, before.projection.timerIDs
	} else if before != nil && next.fork == nil && (rowOnly || mark == nil || startingWatch) {
		if err := restoreExports(brain, &next.full, &next.compact); err != nil {
			return readResult{}, err
		}
		steps, _, _ = reconcileExports(next.full, next.compact)
		next.effective, _ = next.overlaySteps(steps, false)
	}
	if !rowOnly {
		for _, step := range next.full.fold.steps {
			if step.Type == "USER_INPUT" && (step.Source == "" || step.Source == "USER_EXPLICIT") {
				h.fullInput = step
				if step.stripped {
					h.fullInput = before.projection.fullInput
				}
				break
			}
		}
	}
	h.mapSteps(next.effective[start:], fallback)
	if step := h.usage.echoStep; step != 0 && r.logf != nil && (before == nil || before.projection.usage.echoStep != step) {
		r.logf("agy: warning: stripped fabricated input frame from assistant reply at step %d", step)
	}
	if rowOnly || mark == nil {
		stripSettledSteps(next.full.fold.steps)
		stripSettledSteps(next.compact.fold.steps)
		stripSettledSteps(next.effective)
	}
	if rowOnly {
		h.compactSummary()
	} else {
		if sameOverlay {
			h.workItems = before.projection.workItems
		} else {
			h.workItems = receiptItems(ov.WorkReceipts)
		}
	}
	slices.Sort(h.appendDelta.changed)
	h.appendDelta.changed = slices.Compact(h.appendDelta.changed)
	next.projection = h
	currentOverlay, _ := regularStat(brain, overlayPath)
	currentInputs, _ := regularStat(brain, inputPath)
	if exportStillContains(brain, TranscriptPath, full) && exportStillContains(brain, CompactTranscriptPath, compact) &&
		sameFile(ovFile, currentOverlay) && sameFile(inputFile, currentInputs) && r.commit(ref, before, next, mark) {
		if r.onUnhandledEvent != nil && len(h.unhandled) > 0 {
			seen := make(map[string]UnhandledEvent)
			if before != nil {
				for _, entry := range before.projection.unhandled {
					seen[entry.id] = entry.event
				}
			}
			for _, entry := range h.unhandled {
				if seen[entry.id] != entry.event {
					r.onUnhandledEvent(entry.event)
				}
			}
		}
		return result, nil
	}
	return readResult{}, errChanged
}

var errChanged = errors.New("conversation export changed during read")

func (g *generation) overlaySteps(steps []agyStep, forked bool) ([]agyStep, string) {
	ov := g.overlay
	if !forked {
		ov.Fork = nil
	}
	steps, hash := applyOverlay(steps, ov)
	return annotateInputs(steps, g.inputs), hash
}

// forkPrefix borrows the parent's snapshot and owns the slice the child will transform.
func (g readResult) forkPrefix() ([]agyStep, error) {
	steps, err := g.parent.effectiveBodies()
	if err != nil {
		return nil, err
	}
	through := *g.overlay.Fork.Through + 1
	i, _ := slices.BinarySearchFunc(steps, through, compareStep)
	for i < len(steps) && steps[i].seq == through {
		i++
	}
	return slices.Clone(steps[:i]), nil
}

func (g readResult) effectiveBodies() ([]agyStep, error) {
	if !slices.ContainsFunc(g.effective, stepBodyStripped) {
		return g.effective, nil
	}
	if g.parent != nil {
		steps, err := g.forkPrefix()
		if err != nil {
			return nil, err
		}
		steps, _ = g.overlaySteps(steps, len(steps) > 0)
		return steps, nil
	}
	brain, err := g.ref.open()
	if err != nil {
		return nil, errChanged
	}
	defer brain.Close()
	full, compact := g.full, g.compact
	if err := restoreExports(brain, &full, &compact); err != nil {
		return nil, err
	}
	steps, _, _ := reconcileExports(full, compact)
	steps, _ = g.overlaySteps(steps, false)
	return steps, nil
}

func restoreExports(brain *os.Root, full, compact *nativeExport) error {
	if err := full.restoreBodies(brain, TranscriptPath); err != nil {
		return err
	}
	return compact.restoreBodies(brain, CompactTranscriptPath)
}

// A remap needs bodies, but keeps the revision already compared with the preceding generation.
func (g *nativeExport) restoreBodies(brain *os.Root, path string) error {
	if !slices.ContainsFunc(g.fold.steps, stepBodyStripped) {
		return nil
	}
	file, err := openRootFile(brain, path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errChanged
		}
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(g.file, opened) || opened.Size() < g.file.Size() ||
		opened.Size() == g.file.Size() && !sameFile(g.file, opened) {
		return errChanged
	}
	fresh := nativeExport{fold: agyFold{conversation: g.fold.conversation, compact: g.fold.compact}}
	if err := fresh.readLines(file, g.length); err != nil {
		return err
	}
	samples, err := exportSamples(file, g.length)
	if err != nil || fresh.length != g.length || samples != g.samples ||
		!slices.EqualFunc(fresh.fold.steps, g.fold.steps, sameFoldedBody) {
		return errChanged
	}
	g.fold = fresh.fold
	g.appendLease = new(atomic.Bool)
	return nil
}

func sameFoldedBody(a, b agyStep) bool {
	return a.record == b.record && a.key == b.key && a.backgroundStart == b.backgroundStart
}

func stepBodyStripped(s agyStep) bool { return s.stripped }

func canAppendSteps(before, after []agyStep) bool {
	if len(before) == 0 || len(after) <= len(before) || after[len(before)].seq <= before[len(before)-1].seq {
		return false
	}
	if slices.ContainsFunc(after[len(before):], stepBodyStripped) {
		return false
	}
	if &before[0] == &after[0] {
		return true // The parser leases spare capacity without mutating the published prefix.
	}
	for i, step := range before {
		if step.record != after[i].record || step.key != after[i].key || step.seq != after[i].seq {
			return false
		}
	}
	return true
}

// Accept the snapshot just parsed if the exporter appended while it was being projected.
// Continue to reject a rewrite, replacement or truncation of the complete prefix.
func exportStillContains(brain *os.Root, path string, parsed nativeExport) bool {
	current, err := regularStat(brain, path)
	if err != nil {
		return false
	}
	if sameFile(parsed.file, current) {
		return true
	}
	if parsed.file == nil || current == nil || current.Size() <= parsed.file.Size() || !os.SameFile(parsed.file, current) {
		return false
	}
	f, err := openRootFile(brain, path)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(current, opened) {
		return false
	}
	samples, err := exportSamples(f, parsed.length)
	return err == nil && samples == parsed.samples
}

var exportSampleSeed = maphash.MakeSeed()

// An exporter grows its JSONL file by complete records. Check both edges of the
// retained bytes for replacement or truncation before seeking past them. A
// same-size rewrite still invalidates the snapshot through its stat.
func exportSamples(f *os.File, length int64) (uint64, error) {
	var hash maphash.Hash
	hash.SetSeed(exportSampleSeed)
	var buf [4096]byte
	n := min(length, int64(len(buf)))
	if _, err := f.ReadAt(buf[:n], 0); err != nil {
		return 0, err
	}
	hash.Write(buf[:n])
	if length > n {
		if _, err := f.ReadAt(buf[:n], length-n); err != nil {
			return 0, err
		}
		hash.Write(buf[:n])
	}
	return hash.Sum64(), nil
}

func readNativeExport(brain *os.Root, conversation, path string, before *generation, compact bool) (nativeExport, error) {
	info, err := regularStat(brain, path)
	if err != nil || info == nil {
		return nativeExport{}, err
	}
	var previous *nativeExport
	if before != nil {
		previous = &before.full
		if compact {
			previous = &before.compact
		}
		if previous.appendLease == nil {
			previous = nil // A reduced row published by a detail read has no native cursor.
		} else if sameFile(info, previous.file) {
			return *previous, nil
		}
	}
	next := nativeExport{file: info, fold: agyFold{conversation: conversation, compact: compact}, appendLease: new(atomic.Bool)}
	err = next.parse(brain, path, previous)
	if errors.Is(err, os.ErrNotExist) {
		err = errChanged
	}
	return next, err
}

func (g *nativeExport) parse(brain *os.Root, path string, before *nativeExport) error {
	file, err := openRootFile(brain, path)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameFile(g.file, opened) {
		return errChanged
	}
	var appendOnly bool
	if before != nil && before.file != nil && os.SameFile(g.file, before.file) && g.file.Size() > before.file.Size() {
		samples, err := exportSamples(file, before.length)
		if err != nil {
			return errChanged
		}
		if samples == before.samples {
			g.fold, g.length = before.fold, before.length
			g.fold.frozen = len(g.fold.steps)
			if !before.appendLease.CompareAndSwap(false, true) {
				g.fold.steps = slices.Clone(g.fold.steps)
				g.fold.frozen = 0
			}
			appendOnly = true
		}
	}
	if _, err := file.Seek(g.length, io.SeekStart); err != nil {
		return err
	}
	if err := g.readLines(file, g.file.Size()); err != nil {
		return err
	}
	g.samples, err = exportSamples(file, g.length)
	if err != nil {
		return errChanged
	}
	g.rev = g.fold.revision()
	if before != nil && before.rev.branch == g.rev.branch {
		g.rev.rewrite = before.rev.rewrite
		if !appendOnly && agyStepsRewritten(before.fold.steps, g.fold.steps) {
			g.rev.rewrite = fmt.Sprintf("%016x.%x", g.samples, opened.ModTime().UnixNano())
		}
	}
	return nil
}

func (g *nativeExport) readLines(file *os.File, end int64) error {
	lines := bufio.NewReaderSize(io.LimitReader(file, end-g.length), 64<<10)
	for {
		line, err := lines.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			prefix := slices.Clone(line)
			var tail []byte
			tail, err = lines.ReadBytes('\n')
			line = append(prefix, tail...)
		}
		if errors.Is(err, io.EOF) {
			return nil // Only consume complete records.
		}
		if err != nil {
			return err
		}
		g.length += int64(len(line))
		g.fold.add(line)
	}
}

// Compact and full are two exports of the same steps. A compact tail can land first, or have no
// full export at all. Read the complete full records when available and align compact records by
// native identity, never by physical line number or an index reused after a rewind.
func reconcileExports(full, compact nativeExport) ([]agyStep, agyRevision, os.FileInfo) {
	main, other := full, compact
	if full.file == nil || len(compact.fold.steps) > 0 && (len(full.fold.steps) == 0 ||
		compact.fold.steps[len(compact.fold.steps)-1].seq > full.fold.steps[len(full.fold.steps)-1].seq) {
		main, other = compact, full
	}
	steps := main.fold.steps
	if !main.fold.compact || len(other.fold.steps) == 0 {
		return steps, main.rev, main.file
	}
	var merged []agyStep
	for i, step := range steps {
		j, found := slices.BinarySearchFunc(other.fold.steps, step.seq, compareStep)
		if !found {
			continue
		}
		match := other.fold.steps[j]
		if step.Index == nil || match.Index == nil || step.CreatedAt == "" || step.CreatedAt != match.CreatedAt ||
			step.Type != match.Type || step.Status != match.Status {
			continue
		}
		if merged == nil {
			merged = slices.Clone(steps)
		}
		match.key, match.branch = step.key, step.branch
		merged[i] = match
	}
	if merged != nil {
		steps = merged
	}
	return steps, main.rev, main.file
}

func compareStep(s agyStep, seq int) int { return s.seq - seq }

type Kind uint8

const (
	Missing Kind = iota
	Unreadable
	Empty
	Normal
	Subagent
)

func classify(steps []agyStep, info os.FileInfo) Kind {
	for _, step := range steps {
		if step.Type == "" && step.Source == "" {
			continue
		}
		switch step.Type {
		case "SYSTEM_MESSAGE", "CORTEX_STEP_TYPE_SYSTEM_MESSAGE":
			return Subagent
		case "USER_INPUT":
			if step.Source != "" && step.Source != "USER_EXPLICIT" && step.Source != "SYSTEM" {
				return Subagent
			}
		}
		return Normal
	}
	if info != nil {
		return Empty
	}
	return Missing
}

func (h *Projection) Kind() Kind                { return h.kind }
func (h *Projection) HasChild(id string) bool   { return h.children[id] }
func (h *Projection) Compaction() (string, int) { return h.summary, h.summarySeq }
