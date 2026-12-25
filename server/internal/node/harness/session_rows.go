package harness

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// MarkOffline preserves explicit stops and failed turns. Both a driver and
// the host projecting a released row can observe the same quiet boundary.
func MarkOffline(s *proto.Session) {
	open := s.Facets != nil && s.Facets.Turn != nil && s.Facets.Turn.Open
	if (s.Status == proto.StatusIdle || s.Status == proto.StatusDone) && !open && s.TurnError == "" &&
		s.Capabilities != nil && s.Capabilities.StopCause == proto.StopUnknown {
		caps := *s.Capabilities
		caps.StopCause = proto.StopIdle
		s.Capabilities = &caps
	}
	s.Status = proto.StatusOffline
}

// EndWork ends what s had under way when its process went: the background commands, the sub-agents and a compaction ran
// in it. A row that kept them stayed at work for good, though the list a manager gets does not say so: its session never
// left an older runner, and a node without runners waited for it and took no update.
func EndWork(s *proto.Session, now time.Time) {
	if s.Compaction != nil && s.Compaction.State == proto.CompactionRunning {
		s.Compaction = nil
	}
	if len(s.Background) > 0 {
		ended := slices.Clone(s.BackgroundEnded())
		for _, task := range s.Background {
			task.Status, task.EndedAt, task.CanStop = proto.TaskStatusCancelled, &now, false
			ended = append(ended, task)
		}
		s.SetBackgroundEnded(ended[max(0, len(ended)-endedKept):])
	}
	s.Background, s.BackgroundWorking = nil, false
	if slices.ContainsFunc(s.Subagents, func(a proto.Subagent) bool { return a.Running }) {
		s.Subagents = slices.Clone(s.Subagents)
		for i := range s.Subagents {
			if a := &s.Subagents[i]; a.Running {
				a.Running, a.Status = false, proto.SubagentStatusCancelled
			}
		}
	}
}

// endedKept bounds the outcomes of background commands a row keeps.
const endedKept = 100

// RetainMovingSessions keeps a draining runner's pre-release rows while the host finishes
// moving those sessions to the successor, preventing a transient missing or stale-row gap.
func RetainMovingSessions(prev, next []proto.Session, moving func(string) bool) []proto.Session {
	if moving == nil || len(prev) == 0 {
		return next
	}
	for _, row := range prev {
		if moving(row.SessionID) && !slices.ContainsFunc(next, func(s proto.Session) bool { return s.SessionID == row.SessionID }) {
			next = append(next, row)
		}
	}
	return next
}

// UpsertSession returns a cloned slice with row replacing an existing entry of the same session id,
// or appended when absent.
func UpsertSession(rows []proto.Session, row proto.Session) []proto.Session {
	out := slices.Clone(rows)
	if i := slices.IndexFunc(out, func(s proto.Session) bool { return s.SessionID == row.SessionID }); i >= 0 {
		out[i] = row
		return out
	}
	return append(out, row)
}

// TakeSession removes the row matching id from rows without mutating the original slice.
func TakeSession(rows []proto.Session, id string) ([]proto.Session, proto.Session, bool) {
	i := slices.IndexFunc(rows, func(s proto.Session) bool { return s.SessionID == id })
	if i < 0 {
		return rows, proto.Session{}, false
	}
	return slices.Delete(slices.Clone(rows), i, i+1), rows[i], true
}

// SortNewestFirst sorts list by UpdatedAt, newest first, rows that tie in the order they came (a stable sort): it sorts
// the rows' positions, then moves each row once. A stable sort of the rows themselves moved each 1,520-byte row over
// and over: 250 us of a 300-row list, against 50 us.
func SortNewestFirst(list []proto.Session) {
	order := make([]int32, len(list))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortStableFunc(order, func(a, b int32) int { return list[b].UpdatedAt.Compare(list[a].UpdatedAt) })
	// Row i takes the row at order[i]: each cycle of the permutation is followed once, its first row held aside.
	for i := range order {
		if order[i] < 0 || int(order[i]) == i {
			continue
		}
		held := list[i]
		j := i
		for {
			k := int(order[j])
			order[j] = -1 // in place
			if k == i {
				list[j] = held
				break
			}
			list[j] = list[k]
			j = k
		}
	}
}

func Snippet(s string) string {
	const most = 200
	s = textfmt.TranscriptPreview(wire.AssistantCardText(s))
	// One pass instead of strings.Fields, Join and []rune over the whole reply: runs of white space become one space,
	// leading and trailing space go, and the walk stops once there is more than most runes to show.
	var out strings.Builder
	out.Grow(min(len(s), most*utf8.UTFMax))
	runes, space := 0, false
	for i, r := range s {
		if unicode.IsSpace(r) {
			space = out.Len() > 0
			continue
		}
		if space {
			if runes == most {
				return truncatedSnippet(out.String())
			}
			out.WriteByte(' ')
			runes++
			space = false
		}
		if runes == most {
			return truncatedSnippet(out.String())
		}
		_, n := utf8.DecodeRuneInString(s[i:])
		out.WriteString(s[i : i+n])
		runes++
	}
	return out.String()
}

// PromptTitle is a first message as a row's title: what the user wrote, not the context blocks it starts with (the
// main conversation's, a Feishu /agent request's, Persona's role for an Agent), or the title of the block it is made of
// only ("continue the old main chat"). Stripped first, clipped after. Every row titled after its first message takes it
// from here, so Persona's naming tells them (title_source "prompt") by one shape.
func PromptTitle(first string) string {
	first = transcript.Title(first)
	if first == "" {
		return ""
	}
	r := []rune(Snippet(first))
	if len(r) > 40 {
		r = append(r[:40], '…')
	}
	return string(r)
}

// truncatedSnippet ends a cut Snippet with "…". Like the string([]rune) it replaces, a cut Snippet has each
// invalid UTF-8 byte as U+FFFD; an uncut one keeps the bytes it had.
func truncatedSnippet(s string) string {
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	return s + "…"
}

type NativeDisplay struct {
	Title func(string) string
	Route func(string) (string, string)
}

func (d NativeDisplay) Apply(row *proto.Session, sharedTerminal bool) {
	title := d.Title(row.SessionID)
	if sharedTerminal {
		if title != "" {
			row.Title = title
		}
		return
	}
	row.Title = title
	row.CodexRoute, row.CodexRouteNote = d.Route(row.SessionID)
}

// DecorateTerminal projects the controls and background work the pane actually supports.
func (a *Native) DecorateTerminal(row *proto.Session, modes func()) {
	if a == nil || a.Route() != StartCodex && a.Route() != StartRuntime {
		modes()
		if a != nil && a.Route() == StartClaude && row.Capabilities == nil && row.PaneID != "" &&
			row.Status != proto.StatusOffline && row.Status != proto.StatusInterrupted {
			row.Capabilities = &proto.SessionCapabilities{
				Read: true, Send: true, Interrupt: true, Approve: true, Terminal: true, Modes: proto.CanModes(true),
			}
		}
	}
}

// ContainingWorkspace matches whole directory components and chooses the deepest registered root.
func ContainingWorkspace(registered map[string]host.Space, paths ...string) host.Space {
	var best host.Space
	length := -1
	for _, dir := range paths {
		for filepath.IsAbs(dir) {
			key := pathutil.FolderKey(dir)
			if workspace, ok := registered[key]; ok && len(key) > length {
				best, length = workspace, len(key)
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return best
}

// FillSpaceDirectories infers each workspace's directory from its panes when the host did not report one.
// Unanimous panes win directly; when panes span multiple directories, a strict majority (>50%) or a unique
// candidate matching the workspace label preserves the workspace's root instead of clearing it.
func FillSpaceDirectories(spaces []host.Space, panes []host.Agent) {
	counts := map[string]map[string]int{}
	totals := map[string]int{}
	for _, p := range panes {
		if p.WorkspaceID == "" || p.Cwd == "" {
			continue
		}
		dir := filepath.Clean(p.Cwd)
		byDir := counts[p.WorkspaceID]
		if byDir == nil {
			byDir = map[string]int{}
			counts[p.WorkspaceID] = byDir
		}
		byDir[dir]++
		totals[p.WorkspaceID]++
	}
	for i := range spaces {
		if spaces[i].Cwd != "" {
			continue
		}
		spaces[i].Cwd = inferSpaceDirectory(spaces[i].Label, counts[spaces[i].ID], totals[spaces[i].ID])
	}
}

func inferSpaceDirectory(label string, byDir map[string]int, total int) string {
	if len(byDir) == 0 {
		return ""
	}
	if len(byDir) == 1 {
		for dir := range byDir {
			return dir
		}
	}
	for dir, count := range byDir {
		if count*2 > total {
			return dir
		}
	}
	if base := spaceLabelBase(label); base != "" {
		match := ""
		for dir := range byDir {
			if filepath.Base(dir) != base {
				continue
			}
			if match != "" {
				return ""
			}
			match = dir
		}
		return match
	}
	return ""
}

func spaceLabelBase(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	if _, rest, ok := strings.Cut(label, " · "); ok && strings.TrimSpace(rest) != "" {
		return strings.TrimSpace(rest)
	}
	return label
}
