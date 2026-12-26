package transcript

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
)

// Opening a big transcript cold (a node that just started, a session not opened for a while) used to parse all of it
// to answer "the last two exchanges": 22 s for 317 MB on a busy machine, past the hub's timeout. Now a cold open of a
// file over 2×windowBytes counts its lines (fast: no JSON) and parses only a window at the end. Pages and after_seq
// that reach before the window parse the window before it, and so on back to the first line; a full text parses back
// only to the line that names its item (findOlder).
// Session-level Meta (turns, tokens, compactions) needs the whole file: it is worked out when first asked for
// (Meta), outside the file's lock.
//
// The items are exactly the ones a full read gives: what a line turns into depends on earlier lines only through
// the state below, and a window starts with it as it would be — the background-task notifications already
// shown (a repeat is dropped) and the calls they name, the reports subagents handed back before their
// notification, and the last "! cmd" input (its output line becomes the call) are read from the earlier lines that
// mention them, as is ultracode's pending command (its delayed attachment repeats command output), and the request
// whose usage the lines just before put on items (a reply's blocks are lines of their own; item_usage.go), and the
// backgrounded Codex commands still running (their terminal record gives only the result, codexPendingAt).
// Those lines are found by a byte search while counting lines, so a Claude window may start at any line; a
// Codex rollout records an item twice only within its turn, so its windows start at a turn (task_started).

// Standalone readers have no host budget. The node supplies its startup
// budget with the file's sources so paging never probes the host.
var windowBytes int64 = 8 << 20

func (f *File) windowSize() int64 { return cmp.Or(f.sources.WindowBytes, windowBytes) }

// window is what a File keeps while lines at its start are not parsed: where each of those lines starts (and where
// the first parsed one does), and which of them carry state for later lines.
type window struct {
	starts    []int64 // starts[i]: offset of line i+1, for the lines before the first window and its first line
	notif     []notifSeed
	bash      []int // lines mentioning a "! cmd" (input or output)
	ultracode []int // lines mentioning ultracode attachments or local command output
	// background: lines mentioning a backgrounded Codex command (codexPendingAt); none in most rollouts.
	background []int
	codex      bool
	splitTurn  bool            // the cold window started inside a large Claude turn
	start      int             // the first window's first line: the File's meta parses from there
	ids        map[string]bool // tasks whose earlier notifications the File's meta has seen
}

// notifSeed is a line mentioning a background-task notification, or a subagent handing its report back, and the
// task's id ("" when it could not be read).
type notifSeed struct {
	line int
	id   string
}

var (
	seedNotification = []byte("<task-notification>")
	seedBash         = []byte("<bash-")
	seedUltracode    = []byte("ultra_effort_")
	seedStdout       = []byte("local-command-stdout")
	seedHandback     = []byte(`"senderTaskId":"`)
	seedAgent        = []byte(`"Agent"`)
	seedTask         = []byte(`"Task"`)
	seedAgentID      = []byte(`agentId:`)
	seedAgentRecord  = []byte(`"agentId"`)
	seedResumedAgent = []byte(`"resumedAgentId"`)
	seedPeer         = []byte(`"peer"`)
	seedBackgrounded = []byte(`"backgrounded"`)
	// seedMarkers are what scanLines looks for; seedBackgrounded stays last (it is left out of a Claude transcript).
	seedMarkers = [][]byte{seedNotification, seedBash, seedUltracode, seedStdout, seedHandback, seedAgent, seedTask, seedAgentID,
		seedAgentRecord, seedResumedAgent, seedPeer, seedBackgrounded}
)

// scanLines reads a file once without parsing it: where each complete line starts, which lines mention a seed marker,
// the first line, and where the last complete line ends (what follows is a line still being written). Big blocks and
// byte searches: a few hundred MB in a fraction of a second.
func scanLines(fh io.ReaderAt, size int64) (starts []int64, notif []notifSeed, bash, ultracode, background []int, first []byte, lastNL int64, err error) {
	const block = 4 << 20
	keep := int64(max(len(seedNotification), len(seedStdout), len(seedHandback)) - 1) // a marker split across two blocks
	buf := make([]byte, block+keep)
	type hit struct {
		off        int64
		id         string // a notification's task id; bash: "!"
		bash       bool
		ultracode  bool
		background bool
	}
	var hits []hit
	starts = append(starts, 0)
	firstDone := false
	claude := false // the first line is read and is no Codex rollout's
	for off := int64(0); off < size; off += block {
		n := min(block+keep, size-off)
		if _, err := fh.ReadAt(buf[:n], off); err != nil && err != io.EOF {
			return nil, nil, nil, nil, nil, nil, 0, err
		}
		data := buf[:n]
		own := min(int64(block), n) // bytes this block owns; the rest is the next block's start, read for markers
		if !firstDone {
			if j := bytes.IndexByte(data[:own], '\n'); j >= 0 {
				first, firstDone = append(first, data[:j]...), true
				claude = !isCodexLine(first)
			} else {
				first = append(first, data[:own]...)
			}
		}
		markers := seedMarkers
		if claude {
			markers = markers[:len(markers)-1] // only a Codex rollout backgrounds commands: a Claude transcript pays nothing
		}
		for _, m := range markers {
			for i := 0; ; {
				j := bytes.Index(data[i:], m)
				if j < 0 || int64(i+j) >= own {
					break
				}
				h := hit{off: off + int64(i+j), bash: bytes.Equal(m, seedBash), ultracode: bytes.Equal(m, seedUltracode) || bytes.Equal(m, seedStdout),
					background: bytes.Equal(m, seedBackgrounded)}
				// A backgrounded command's id, and whether the line is one, are read with the line (codexPendingAt).
				if bytes.Equal(m, seedHandback) {
					near := data[i+j+len(m) : min(len(data), i+j+len(m)+200)]
					if z := bytes.IndexByte(near, '"'); z > 0 {
						h.id = string(near[:z])
					}
				} else if !h.bash && !h.ultracode && !h.background { // the task id follows the marker: "<task-notification>\n<task-id>…</task-id>"
					near := data[i+j : min(len(data), i+j+4096)]
					if end := bytes.Index(near, []byte("</task-notification>")); end >= 0 {
						near = near[:end]
					}
					foundID := false
					for rest := near; ; {
						a := bytes.Index(rest, []byte("<task-id>"))
						if a < 0 {
							break
						}
						rest = rest[a+len("<task-id>"):]
						z := bytes.Index(rest, []byte("</task-id>"))
						if z < 0 {
							break
						}
						if id := strings.TrimSpace(string(rest[:z])); id != "" {
							hID := h
							hID.id = id
							hits = append(hits, hID)
							foundID = true
						}
						rest = rest[z+len("</task-id>"):]
					}
					if foundID {
						i += j + 1
						continue
					}
				}
				hits = append(hits, h)
				i += j + 1
			}
		}
		for i := int64(0); i < own; {
			j := bytes.IndexByte(data[i:own], '\n')
			if j < 0 {
				break
			}
			i += int64(j) + 1
			lastNL = off + i
			starts = append(starts, lastNL)
		}
	}
	starts = starts[:len(starts)-1] // the last entry is where the line still being written (or nothing) starts
	sort.Slice(hits, func(i, j int) bool { return hits[i].off < hits[j].off })
	for _, h := range hits {
		if h.off >= lastNL {
			break
		}
		line := sort.Search(len(starts), func(i int) bool { return starts[i] > h.off }) // 1-based line holding h
		if h.background {
			if len(background) == 0 || background[len(background)-1] != line {
				background = append(background, line)
			}
		} else if h.ultracode {
			if len(ultracode) == 0 || ultracode[len(ultracode)-1] != line {
				ultracode = append(ultracode, line)
			}
		} else if h.bash {
			if len(bash) == 0 || bash[len(bash)-1] != line {
				bash = append(bash, line)
			}
		} else {
			length := lastNL - starts[line-1]
			if line < len(starts) {
				length = starts[line] - starts[line-1]
			}
			if length > 64<<10 {
				var prefix [1024]byte
				n, _ := fh.ReadAt(prefix[:], starts[line-1])
				if seedRequestTypeRe.Match(prefix[:n]) {
					continue
				}
			}
			notif = append(notif, notifSeed{line, seedKey(h.id)})
		}
	}
	return starts, notif, bash, ultracode, background, first, lastNL, nil
}

// openWindow reads a big file cold: counts its lines and parses the window at its end. Very large Claude turns
// can start at a complete line inside the turn. Smaller files and Codex keep their turn-aligned behavior.
// Callers hold f.mu.
func (f *File) openWindow(fh windowSource, size int64) (fresh []proto.Item, ok bool, err error) {
	w, firstHash, lastNL, err := f.windowIndex(fh, size)
	if err != nil {
		return nil, false, err
	}
	starts := w.starts
	n := len(starts)
	if n == 0 {
		return nil, false, nil
	}
	// The window starts at the line windowBytes before the end (Codex: the turn starting there or before).
	width := f.windowSize()
	from := sort.Search(n, func(i int) bool { return starts[i] >= size-width })
	b := max(from, 1)
	if w.codex || f.sources.Agent != "" {
		b = f.findTurn(fh, w, b, lastNL, size-4*width)
	}
	if b <= 1 {
		if w.codex || size <= 4*width {
			return nil, false, nil
		}
		// Use the last complete record even when it alone exceeds the byte window.
		b = min(n, 1+sort.Search(n, func(i int) bool { return starts[i] >= lastNL-width }))
		w.splitTurn = true
	}
	data := make([]byte, lastNL-starts[b-1])
	if _, err := fh.ReadAt(data, starts[b-1]); err != nil {
		return nil, false, err
	}
	w.start, w.starts = b, starts[:b]
	// The tasks the seed read the earlier lines of, notifications and messages (senderTaskId) alike: a new line naming
	// one of them does not read those lines again (seeNotifications), which would start its agent over as running
	// and then drop the notification that ended it as one already shown.
	w.ids = seedTaskIDs(data)
	meta := f.seeded(fh, w, b, lastNL, w.ids)
	f.seedSplitTools(fh, w, b, data, &meta)
	meta.claudeReceiptParent = newClaudeReceiptParent(fh, w, b, meta.Sidechain)
	f.enableToolLoop(&meta)
	var kept []proto.Item
	f.refs = nil
	f.tree = f.freshTree()
	f.parseLines(data, starts[b-1], b, &meta, f.tree, &kept, &fresh)
	meta.claudeReceiptParent = nil
	tail := make([]byte, size-lastNL)
	if _, err := fh.ReadAt(tail, lastNL); err != nil && err != io.EOF {
		return nil, false, err
	}
	f.meta, f.items, f.win = meta, kept, w
	f.invalidateTurnSnapshot()
	f.lines, f.base, f.offset, f.partial = n, b-1, size, tail
	f.firstHash = firstHash
	f.partialMeta = true
	return fresh, true, nil
}

// seeNotifications brings the File's meta up to date before it parses new lines (data): notifications of tasks
// it has not seen yet, from lines before the first window, so a repeat arriving now is dropped as a full read
// drops it. Callers hold f.mu.
func (f *File) seeNotifications(data []byte) {
	w := f.win
	if w == nil || !f.partialMeta {
		return
	}
	fresh := map[string]bool{}
	for id := range seedTaskIDs(data) {
		if !w.ids[id] {
			fresh[id], w.ids[id] = true, true
		}
	}
	if len(fresh) == 0 && (!w.splitTurn || !bytes.Contains(data, claudeToolResultMarker)) {
		return
	}
	fh, err := openTranscript(f.Path)
	if err != nil {
		return
	}
	defer fh.Close()
	f.seedSplitTools(fh, w, w.start, data, &f.meta)
	if len(fresh) == 0 {
		return
	}
	scratch := Meta{Sidechain: f.meta.Sidechain, Codex: w.codex, notified: f.meta.notified, taskCalls: maps.Clone(f.meta.taskCalls),
		handbacks: f.meta.handbacks, agentCalls: maps.Clone(f.meta.agentCalls)}
	last := 0
	wanted := seedKeys(fresh)
	for _, s := range w.notif {
		if s.line >= w.start {
			break
		}
		if s.line == last || (s.id != "" && !wanted[s.id]) {
			continue
		}
		last = s.line
		line := make([]byte, w.lineStart(s.line+1, 0)-w.starts[s.line-1])
		if _, err := fh.ReadAt(line, w.starts[s.line-1]); err == nil || err == io.EOF {
			ParseLine(s.line, bytes.TrimRight(line, "\n"), &scratch)
		}
	}
	f.meta.notified, f.meta.handbacks = scratch.notified, scratch.handbacks
	for id := range fresh {
		call := scratch.taskCalls[id]
		if call == "" {
			continue
		}
		if f.meta.taskCalls == nil {
			f.meta.taskCalls = map[string]string{}
		}
		f.meta.taskCalls[id] = call
		if agent, ok := scratch.agentCalls[call]; ok {
			if f.meta.agentCalls == nil {
				f.meta.agentCalls = map[string]agentCall{}
			}
			f.meta.agentCalls[call] = agent
		}
	}
}

// lineStart is where line n (1-based) starts; one past the last line known gives end.
func (w *window) lineStart(n int, end int64) int64 {
	if n-1 < len(w.starts) {
		return w.starts[n-1]
	}
	return end
}

// findTurn finds the last line at or before line `at` that starts a turn, not looking at lines starting before
// floor; 0 when there is none. Lines are read back from `at` a block at a time; end is where line `at` ends at the
// latest (the start of the line after it, or the end of the last line).
func (f *File) findTurn(fh io.ReaderAt, w *window, at int, end, floor int64) int {
	hi := at
	for hi >= 1 && w.starts[hi-1] >= floor {
		lo := hi
		for lo > 1 && w.starts[lo-2] >= floor && w.starts[hi-1]-w.starts[lo-2] < min(f.windowSize(), 64<<10) {
			lo--
		}
		blockEnd := end
		if hi < len(w.starts) {
			blockEnd = w.starts[hi]
		}
		data := make([]byte, blockEnd-w.starts[lo-1])
		if _, err := fh.ReadAt(data, w.starts[lo-1]); err != nil && err != io.EOF {
			return 0
		}
		for n := hi; n >= lo; n-- {
			a := w.starts[n-1] - w.starts[lo-1]
			z := int64(len(data))
			if n < hi {
				z = w.starts[n] - w.starts[lo-1]
			}
			line := bytes.TrimRight(data[a:z], "\n")
			if f.startsTurn(n, line, w.codex) {
				return n
			}
		}
		hi = lo - 1
	}
	return 0
}

// startsTurn finds a source boundary that can be projected independently.
func (f *File) startsTurn(seq int, line []byte, codex bool) bool {
	if codex {
		return bytes.Contains(line, []byte(`"type":"task_started"`))
	}
	if !bytes.Contains(line, []byte(`"type":"user"`)) || bytes.Contains(line, []byte(`"type":"tool_result"`)) {
		return false
	}
	meta := Meta{Sidechain: f.meta.Sidechain}
	for _, item := range ParseLine(seq, line, &meta) {
		if item.Role == "user" && (item.Kind == proto.KindText || item.Kind == proto.KindImage) && item.From == "" && !item.Queued && !meta.localTurn {
			return true
		}
	}
	return false
}

// seeded is the parser state for a window starting at line b naming the tasks ids: what the earlier lines leave
// behind that changes what later lines turn into. Notifications already shown (a repeat is dropped), the calls
// they name and the reports handed back: only the earlier lines for a task the window mentions are read. The pending "! cmd": the last earlier line that is a "! cmd"
// input or output decides it. The request whose usage items already carry: the lines just before (seedUsage).
func (f *File) seeded(fh io.ReaderAt, w *window, b int, end int64, ids map[string]bool) Meta {
	readLine := func(n int) []byte {
		line := make([]byte, w.lineStart(n+1, end)-w.starts[n-1])
		if _, err := fh.ReadAt(line, w.starts[n-1]); err != nil && err != io.EOF {
			return nil
		}
		return bytes.TrimRight(line, "\n")
	}
	scratch := Meta{Sidechain: f.meta.Sidechain, Codex: w.codex}
	last := 0
	wanted := seedKeys(ids)
	for _, s := range w.notif {
		if s.line >= b {
			break
		}
		if s.line == last || (s.id != "" && !wanted[s.id]) {
			continue
		}
		last = s.line
		if line := readLine(s.line); line != nil {
			ParseLine(s.line, line, &scratch)
		}
	}
	const unset = "\x00"
	bash := ""
	for i := len(w.bash) - 1; i >= 0; i-- {
		if w.bash[i] >= b {
			continue
		}
		probe := Meta{Sidechain: f.meta.Sidechain, Codex: w.codex, bashInput: unset}
		if line := readLine(w.bash[i]); line != nil {
			ParseLine(w.bash[i], line, &probe)
		}
		if probe.bashInput != unset {
			bash = probe.bashInput
			break
		}
	}
	ultra := Meta{Sidechain: f.meta.Sidechain, Codex: w.codex, UltracodeSince: f.meta.UltracodeSince}
	for _, n := range w.ultracode {
		if n >= b {
			break
		}
		// Request blobs repeat command output and reminders from the entire conversation. Like node's bgScan,
		// skip huge lines before allocating or decoding them, preserving the bounded cold-open window.
		if w.lineStart(n+1, end)-w.starts[n-1] > 64<<10 {
			continue
		}
		if line := readLine(n); line != nil {
			ParseLine(n, line, &ultra)
		}
	}
	size := func(n int) int64 { return w.lineStart(n+1, end) - w.starts[n-1] }
	usage, codexTotal := f.seedUsage(seedLines{line: readLine, size: size,
		head: func(n int, most int64) []byte {
			head := make([]byte, min(size(n), most))
			if _, err := fh.ReadAt(head, w.starts[n-1]); err != nil && err != io.EOF {
				return nil
			}
			return head
		},
		tokenCount: func(before int) int {
			at := w.lineStart(before, end)
			return lastMentionWithin(fh, w.starts, at, max(at-seedCodexSearch, 0), [][]byte{codexTokenCount})
		},
	}, b, w.codex)
	var pending map[string]bool
	var pendingIDs []string
	if w.codex {
		pending, pendingIDs = f.codexPendingAt(fh, w, b, end, readLine)
	}
	// A subagent's own work starts at its first user line (a fork's copied context is its first two lines at most): a
	// later window is past it. A window at the second line is past it when the first line is the subagent's prompt.
	sawUser := b > 2
	if b == 2 && f.meta.Sidechain {
		if line := readLine(1); line != nil {
			probe := Meta{Sidechain: true}
			ParseLine(1, line, &probe)
			sawUser = probe.sawUser
		}
	}
	if w.splitTurn && f.sources.Agent != "" {
		// A tail within a turn still shares the earlier input's facet identity.
		const previousTurn = "\x00"
		firstImage := b
		lastMatchingMention(fh, w.starts, w.starts[b-1], 0, [][]byte{[]byte(`"type":"user"`)}, func(n int) bool {
			if size(n) > 64<<10 {
				var head [1024]byte
				got, _ := fh.ReadAt(head[:], w.starts[n-1])
				if !bytes.Contains(head[:got], []byte(`"type":"user"`)) || bytes.Contains(head[:got], []byte(`"type":"tool_result"`)) {
					return false
				}
			}
			line := readLine(n)
			if bytes.Contains(line, []byte(`"type":"tool_result"`)) {
				return false
			}
			probe := Meta{Sidechain: f.meta.Sidechain, sawUser: n > 2, facetTurn: previousTurn}
			for _, item := range f.parseLine(n, line, &probe) {
				if item.Kind == proto.KindImage && !item.Queued && item.Facets.Input != nil {
					firstImage = min(firstImage, n)
				}
			}
			if probe.facetTurn != previousTurn {
				scratch.facetTurn = probe.facetTurn
				return true
			}
			return false
		})
		if scratch.facetTurn == "" && firstImage < b {
			scratch.facetTurn = fmt.Sprintf("t%d", firstImage)
		}
	}
	return Meta{Sidechain: f.meta.Sidechain, Codex: w.codex, notified: scratch.notified, taskCalls: scratch.taskCalls,
		handbacks: scratch.handbacks, agentCalls: scratch.agentCalls, bashInput: bash,
		Ultracode: ultra.Ultracode, UltracodeAt: ultra.UltracodeAt, UltracodeSince: ultra.UltracodeSince, ultracodeCommand: ultra.ultracodeCommand,
		usage: usage, codexTotal: tokenuse.CodexTotalFrom(codexTotal), sawUser: sawUser,
		codexPending: pending, codexPendingIDs: pendingIDs, facetTurn: scratch.facetTurn}
}

// codexPendingAt is the backgrounded Codex commands a full read has pending when it reaches line b: started in the
// background (codexCommandLines) with no terminal record yet. A window starting with them gives only the result of
// their terminal record, under the call an earlier window shows (#10817). Only the lines that mention such a command
// are read: the backgrounded records scanLines found, and back from b to the turn of each command's last one, the lines
// naming its id. That last record leaves the command pending unless a terminal record for it is in that turn (before
// it: the repeat is dropped as one already finished; after it: it finished) or in a later turn before b. Rollouts
// with no backgrounded command before b read nothing.
func (f *File) codexPendingAt(fh io.ReaderAt, w *window, b int, end int64, readLine func(int) []byte) (map[string]bool, []string) {
	last := map[string]int{} // a command's last backgrounded record before b
	for _, n := range w.background {
		if n >= b {
			break
		}
		line := readLine(n)
		if line == nil {
			continue
		}
		items := ParseLine(n, line, &Meta{Codex: true})
		for _, it := range items {
			if it.Kind == proto.KindToolUse && it.ToolUseID != "" && !slices.ContainsFunc(items, func(r proto.Item) bool {
				return r.Kind == proto.KindToolResult && r.ToolUseID == it.ToolUseID
			}) {
				last[it.ToolUseID] = n
			}
		}
	}
	if len(last) == 0 {
		return nil, nil
	}
	turn := map[string]int{} // the line starting the turn of a command's last backgrounded record
	floor := int64(-1)
	var needles [][]byte
	for id, n := range last {
		t := max(f.findTurn(fh, w, n, w.lineStart(n+1, end), 0), 1)
		turn[id] = t
		if floor < 0 || w.starts[t-1] < floor {
			floor = w.starts[t-1]
		}
		needles = append(needles, quoteID(id))
	}
	finished := map[string]bool{}
	for at := w.starts[b-1]; at > floor && len(finished) < len(last); {
		m := lastMentionWithin(fh, w.starts, at, floor, needles)
		if m == 0 {
			break
		}
		if line := readLine(m); line != nil {
			for _, it := range ParseLine(m, line, &Meta{Codex: true}) {
				if it.Kind == proto.KindToolResult && last[it.ToolUseID] > 0 && m >= turn[it.ToolUseID] {
					finished[it.ToolUseID] = true
				}
			}
		}
		at = w.starts[m-1]
	}
	var ids []string
	for id := range last {
		if !finished[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// oldest first, as a full read queues them; the cap keeps the newest (codexPendingAdd)
	slices.SortFunc(ids, func(a, b string) int { return cmp.Compare(last[a], last[b]) })
	if len(ids) > codexPendingKept {
		ids = ids[len(ids)-codexPendingKept:]
	}
	pending := make(map[string]bool, len(ids))
	for _, id := range ids {
		pending[id] = true
	}
	return pending, ids
}

// codexTokenCount marks a rollout's token_count line (seedCodexTotal).
var codexTokenCount = []byte(`"type":"token_count"`)

var taskIDRe = lazyre.New(`<task-id>([^<]{1,200})</task-id>`)
var seedRequestTypeRe = lazyre.New(`"type"\s*:\s*"(?:api-request-blob|api-request-shape|tools-used)"`)
var peerTaskIDRe = lazyre.New(`"(?:senderTaskId|from)"\s*:\s*"([^"\\]{1,200})"`)

func seedTaskIDs(data []byte) map[string]bool {
	ids := map[string]bool{}
	for _, re := range []*lazyre.Regexp{taskIDRe, peerTaskIDRe} {
		for _, m := range re.FindAllSubmatch(data, -1) {
			ids[string(m[1])] = true
		}
	}
	return ids
}

// parseLines parses complete lines in data (starting at file offset pos, line number n) into meta: the stored (light)
// items go to kept, the ones to send (light, images kept) to sent when it is not nil. Callers hold f.mu.
func (f *File) parseLines(data []byte, pos int64, n int, meta *Meta, tree *branchTree, kept, sent *[]proto.Item) {
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return
		}
		line, at := data[:i], pos
		data, pos = data[i+1:], pos+int64(i)+1
		if len(bytes.TrimSpace(line)) > 0 {
			items := f.parseLine(n, line, meta)
			if trackLine(tree, meta, items, kept, sent) { // on a branch that was gone back over (branch.go)
				n++
				continue
			}
			for _, it := range items {
				meta.retireCodexWorkDisplay(&it, kept, sent)
				if sent != nil {
					s, _ := light(it, true)
					*sent = append(*sent, s)
				}
				k, cut := light(it, false)
				*kept = append(*kept, k)
				if cut || it.SourceFingerprint != "" {
					f.rememberLine(n, lineRef{at, i})
				}
			}
		}
		n++
	}
}

// loadOlder parses the window before the parsed lines; it says how many bytes that was (0: nothing left, or the
// file changed). Callers hold f.mu.
func (f *File) loadOlder() int64 {
	if f.base == 0 || f.win == nil {
		return 0
	}
	fh, err := openTranscript(f.Path)
	if err != nil {
		return 0
	}
	defer fh.Close()
	if st, err := statOpenedTranscript(fh); err != nil || (f.ino != 0 && inode(st) != f.ino) {
		return 0 // replaced: the next Refresh starts over
	}
	w := f.win
	end := w.starts[f.base] // where the parsed lines start
	width := f.windowSize()
	from := sort.Search(f.base, func(i int) bool { return w.starts[i] >= end-width })
	b := max(min(from+1, f.base), 1)
	if w.codex || f.sources.Agent != "" {
		floor := int64(0)
		if w.splitTurn {
			floor = end - 4*width
		}
		if turn := f.findTurn(fh, w, b, end, floor); turn != 0 {
			b = turn
		} else if floor <= 0 {
			b = 1 // the first line starts everything
		}
	}
	data := make([]byte, end-w.starts[b-1])
	if _, err := fh.ReadAt(data, w.starts[b-1]); err != nil && err != io.EOF {
		return 0
	}
	meta := f.seeded(fh, w, b, end, seedTaskIDs(data))
	f.seedSplitTools(fh, w, b, data, &meta)
	meta.claudeReceiptParent = newClaudeReceiptParent(fh, w, b, meta.Sidechain)
	var older []proto.Item
	if f.tree != nil && f.tree.complete {
		f.parseLines(data, w.starts[b-1], b, &meta, nil, &older, nil)
		older = withoutLines(older, f.tree.hidden)
		return f.storeOlder(b, older, len(data))
	}
	pre := &branchTree{}
	f.parseLines(data, w.starts[b-1], b, &meta, pre, &older, nil)
	// A branch can start in the lines before and be abandoned in the lines after: the tree is worked out again over
	// both, and what it now holds abandoned goes out of the items already there and the ones just read. A client that
	// had them sees the history token change.
	if f.tree == nil {
		f.tree = &branchTree{}
	}
	before := len(f.items)
	if len(f.tree.prepend(pre.recs)) > 0 || len(pre.hidden) > 0 {
		older = withoutLines(older, f.tree.hidden)
		f.items = withoutLines(f.items, f.tree.hidden)
	}
	if len(f.items) != before {
		f.invalidateTurnSnapshot()
	}
	return f.storeOlder(b, older, len(data))
}

func (f *File) storeOlder(b int, older []proto.Item, bytesRead int) int64 {
	if len(older) > 0 {
		f.invalidateTurnSnapshot()
	}
	f.items = append(older, f.items...)
	f.base = b - 1
	if f.base == 0 && !f.partialMeta {
		f.win = nil
	}
	return int64(bytesRead)
}

// pageBudget is how much one page may parse back: a page of a long turn (a subagent's transcript is one prompt and
// hundreds of MB of work) comes back shorter, its earlier part on the next page, instead of parsing the whole file.
func (f *File) pageBudget() int64 { return 3 * f.windowSize() }

// ensureItems parses back until more than n items come before beforeSeq (0: the end) — one more than a page of n
// needs, so the page knows whether anything is older — or the first line is parsed, or the page's budget is spent.
// Callers hold f.mu.
func (f *File) ensureItems(beforeSeq, n int) {
	for spent := int64(0); f.base > 0 && f.before(beforeSeq) <= n && (spent < f.pageBudget() || f.before(beforeSeq) == 0); {
		got := f.loadOlder()
		if got == 0 {
			return
		}
		spent += got
	}
}

// ensureTurns parses back until the page PageTurns takes (`turns` exchanges or maxItems items before beforeSeq) has
// an item before it, or the first line is parsed, or the page's budget is spent and it has an item. Callers hold f.mu.
func (f *File) ensureTurns(beforeSeq, turns, maxItems int, boundary func(proto.Item) bool) {
	for spent := int64(0); f.base > 0; {
		end := f.before(beforeSeq)
		// Past the budget the page comes back short — but never empty while there is more: an empty page has no seq
		// to ask further back from.
		if spent >= f.pageBudget() && end > 0 {
			return
		}
		start, _ := proto.ExchangeStart(f.items[:end], turns, maxItems, boundary)
		if start > 0 {
			return
		}
		got := f.loadOlder()
		if got == 0 {
			return
		}
		spent += got
	}
}

// ensureAfter parses back until everything after afterSeq is parsed. Callers hold f.mu.
func (f *File) ensureAfter(afterSeq int) {
	for f.base > afterSeq && f.loadOlder() > 0 {
	}
}

// findOlder finds an item that is not among the parsed ones in the lines not parsed yet, parsing back only to the last
// of them that names its line: the uuid or Codex item id before the id's "#<n>", quoted as JSON writes it (a Codex
// FileChange's "<id>-<n>" is named by "<id>"), or the seq of a "line<seq>" id unless that Claude line has a uuid
// (its items are named by the uuid). A line that names it without holding it (a child's parentUuid, a call's output)
// sends the search further back. An id no line names loads nothing: a stale or mistyped one used to parse the whole
// file under the lock and keep all of it. Callers hold f.mu.
func (f *File) findOlder(id string) (proto.Item, bool, error) {
	if f.base == 0 || f.win == nil || id == "" {
		return proto.Item{}, false, nil
	}
	fh, err := openTranscript(f.Path)
	if err != nil {
		return proto.Item{}, false, err
	}
	defer fh.Close()
	stem := uuidOf(id)
	if rest, ok := strings.CutPrefix(stem, "line"); ok {
		if n, err := strconv.Atoi(rest); err == nil && n > 0 && strconv.Itoa(n) == rest {
			if n <= f.base && !f.win.codex && claudeLineUUID(fh, f.win.starts, n) != "" {
				return proto.Item{}, false, nil // a stale id: a rewind or a replaced file moved its line
			}
			f.ensureAfter(n - 1)
			if n <= f.base {
				return proto.Item{}, false, fmt.Errorf("could not read transcript line %d", n)
			}
			it, found := f.item(id)
			return it, found, nil
		}
	}
	needles := [][]byte{quoteID(stem)}
	if i := strings.LastIndexByte(stem, '-'); i > 0 && i < len(stem)-1 && strings.Trim(stem[i+1:], "0123456789") == "" {
		needles = append(needles, quoteID(stem[:i]))
	}
	for f.base > 0 && f.win != nil {
		line := lastMention(fh, f.win.starts, f.win.starts[f.base], needles)
		if line == 0 {
			return proto.Item{}, false, nil
		}
		base := f.base
		f.ensureAfter(line - 1)
		if it, ok := f.item(id); ok {
			return it, true, nil
		}
		if f.base == base { // the file changed: loadOlder parsed nothing
			return proto.Item{}, false, nil
		}
	}
	return proto.Item{}, false, nil
}

// claudeLineUUID is the uuid of line n (1-based, starts as in window) of a Claude transcript, which names the line's
// items by it; "" when it has none or cannot be read. The caller knows the file is not a Codex rollout, so the line is
// not tested again.
func claudeLineUUID(fh io.ReaderAt, starts []int64, n int) string {
	if n < 1 || n >= len(starts) {
		return ""
	}
	data := make([]byte, starts[n]-starts[n-1])
	if _, err := fh.ReadAt(data, starts[n-1]); err != nil && err != io.EOF {
		return ""
	}
	var e struct {
		UUID string `json:"uuid"`
	}
	if unmarshalLine(data, &e) != nil {
		return ""
	}
	return e.UUID
}

// quoteID is an id as a JSON string in a transcript line (ids are plain ASCII; the escaping is for odd ones).
func quoteID(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// lastMention is the line (1-based, starts as in window) holding the last of the needles found in the file's bytes
// before end, read back a block at a time; 0 when none is (or the file cannot be read).
func lastMention(fh io.ReaderAt, starts []int64, end int64, needles [][]byte) int {
	return lastMentionWithin(fh, starts, end, 0, needles)
}

// lastMentionWithin is lastMention looking back only to floor.
func lastMentionWithin(fh io.ReaderAt, starts []int64, end, floor int64, needles [][]byte) int {
	return lastMatchingMention(fh, starts, end, floor, needles, nil)
}

func lastMatchingMention(fh io.ReaderAt, starts []int64, end, floor int64, needles [][]byte, accept func(int) bool) int {
	const block = 4 << 20
	keep := 0 // a needle split across two blocks
	for _, n := range needles {
		keep = max(keep, len(n)-1)
	}
	buf := make([]byte, min(end-floor, block+int64(keep)))
	for hi := end; hi > floor; {
		lo := max(hi-block, floor)
		data := buf[:min(hi+int64(keep), end)-lo]
		if _, err := fh.ReadAt(data, lo); err != nil && err != io.EOF {
			return 0
		}
		at := -1
		for _, n := range needles { // the last one, by forward searches: bytes.Index is much faster than LastIndex
			line := 0
			for i := 0; ; {
				j := bytes.Index(data[i:], n)
				if j < 0 {
					break
				}
				i += j + 1
				if accept != nil {
					next := sort.Search(len(starts), func(k int) bool { return starts[k] > lo+int64(i-1) })
					if next == line {
						continue
					}
					line = next
					if !accept(line) {
						continue
					}
				}
				at = max(at, i-1)
			}
		}
		if at >= 0 {
			off := lo + int64(at)
			return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
		}
		hi = lo
	}
	return 0
}

// fullMetaFlight shares one full metadata replay between concurrent readers.
type fullMetaFlight struct {
	done   chan struct{}
	result Meta
}

// fullMeta works out the session-level Meta of a file opened by its end. A single reader scans the
// complete lines in order and catches up with any concurrent refresh, all outside the paging lock.
func (f *File) fullMeta() Meta {
	f.mu.Lock()
	if !f.partialMeta {
		m := f.meta
		f.mu.Unlock()
		return m
	}
	if flight := f.metaFlight; flight != nil {
		f.mu.Unlock()
		<-flight.done
		return flight.result
	}
	flight := &fullMetaFlight{done: make(chan struct{})}
	f.metaFlight = flight
	source, sources := f.revision(), f.sources
	f.mu.Unlock()

	m := scanMeta(sources)
	var from int64
	seq := 1
	for {
		err := source.scan(from, seq, true, func(n int, line []byte) { ParseLine(n, line, &m) })
		m.tree = treeLine{}
		f.mu.Lock()
		current := f.revision()
		if !f.partialMeta || current == source {
			if f.partialMeta && err == nil {
				m.toolLoop = f.meta.toolLoop
				f.meta, f.partialMeta = m, false
				if f.base == 0 {
					f.win = nil
				}
			}
			flight.result, f.metaFlight = f.meta, nil
			close(flight.done)
			f.mu.Unlock()
			return flight.result
		}
		f.mu.Unlock()
		if err == nil && current.extends(source) {
			from, seq = source.end, source.lines+1
		} else {
			from, seq, m = 0, 1, scanMeta(sources)
		}
		source = current
	}
}
