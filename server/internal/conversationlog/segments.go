package conversationlog

import (
	"errors"
	"math"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Logical cursors must also fit clients whose sequence type is a signed int32.
const MaxLogicalSeq = math.MaxInt32 - 1

var ErrSequenceOverflow = errors.New("conversation sequence exceeds the supported range")

// Segment is a physical source's immutable position in a logical conversation.
// FrozenEnd counts source lines, including lines without normalized items.
type Segment struct {
	Launcher       string `json:"launcher,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	ID             string `json:"id"`
	Ordinal        int    `json:"ordinal"`
	MachineID      string `json:"machine_id"`
	SessionID      string `json:"session_id"`
	Engine         string `json:"engine"`
	SourceHistory  string `json:"source_history"`
	SourceRevision int64  `json:"source_revision"`
	Offset         int    `json:"offset"`
	FrozenEnd      *int   `json:"frozen_end,omitempty"`
	State          string `json:"state"`
	ClosePending   bool   `json:"close_pending,omitempty"`
}

func (s Segment) Seq(source int) (int, error) {
	if source < 0 || s.Offset < 0 || s.Offset > MaxLogicalSeq || source > MaxLogicalSeq-s.Offset {
		return 0, ErrSequenceOverflow
	}
	return s.Offset + source, nil
}

func (s Segment) ItemID(id string) string {
	if s.Ordinal == 1 || id == "" {
		return id
	}
	return proto.SegmentItemID(s.ID, id)
}

// ProjectSeq maps a physical item or input to its public line, excluding the
// private tail of a frozen segment.
func (s Segment) ProjectSeq(source int) (int, bool, error) {
	if s.FrozenEnd != nil && source > *s.FrozenEnd {
		return 0, false, nil
	}
	seq, err := s.Seq(source)
	return seq, err == nil, err
}

// Project copies reference-bearing fields, never mutating a shared runtime item.
// A retired tail stays in physical storage but is outside its frozen projection.
func (s Segment) Project(it proto.Item, machine, session, history string) (proto.Item, bool, error) {
	seq, visible, err := s.ProjectSeq(it.Seq)
	if !visible {
		return proto.Item{}, false, err
	}
	it.ID, it.Seq = s.ItemID(it.ID), seq
	if s.Ordinal > 1 {
		if it.ToolUseID != "" {
			it.ToolUseID = s.ItemID(it.ToolUseID)
		}
		if it.SourceFingerprint != "" {
			it.SourceFingerprint = s.ItemID(it.SourceFingerprint)
		}
	}
	if it.Stored != nil {
		copy := *it.Stored
		copy.MachineID, copy.SessionID, copy.History, copy.ItemID = machine, session, history, it.ID
		it.Stored = &copy
	}
	if it.Fold != nil {
		copy := *it.Fold
		copy.ThroughSeq, err = s.Seq(copy.ThroughSeq)
		if err != nil {
			return proto.Item{}, false, err
		}
		copy.ThroughID = s.ItemID(copy.ThroughID)
		copy.Images = append([]proto.FoldImage(nil), copy.Images...)
		for i := range copy.Images {
			if copy.Images[i].ItemID != "" {
				copy.Images[i].ItemID = s.ItemID(copy.Images[i].ItemID)
			}
			if copy.Images[i].ToolUseID != "" {
				copy.Images[i].ToolUseID = s.ItemID(copy.Images[i].ToolUseID)
			}
		}
		copy.Tasks = append([]proto.FoldTaskSnapshot(nil), copy.Tasks...)
		for i := range copy.Tasks {
			copy.Tasks[i].SourceItemID = s.ItemID(copy.Tasks[i].SourceItemID)
			if copy.Tasks[i].SourceToolUseID != "" {
				copy.Tasks[i].SourceToolUseID = s.ItemID(copy.Tasks[i].SourceToolUseID)
			}
			copy.Tasks[i].SourceSeq, err = s.Seq(copy.Tasks[i].SourceSeq)
			if err != nil {
				return proto.Item{}, false, err
			}
		}
		if copy.LatestThinking != nil {
			projected, ok, e := s.Project(*copy.LatestThinking, machine, session, history)
			if e != nil {
				return proto.Item{}, false, e
			}
			copy.LatestThinking = nil
			if ok {
				copy.LatestThinking = &projected
			}
		}
		it.Fold = &copy
	}
	return it, true, nil
}

// ProjectSession names the calls in this segment's session row as Project names them in the chat. A reader can tell an
// item's segment from its ID, but not the row's. The lists stay the runtime's: they are copied, never written to.
func (s Segment) ProjectSession(row proto.Session) proto.Session {
	if s.Ordinal == 1 {
		return row
	}
	row.Subagents, row.Workflows = slices.Clone(row.Subagents), slices.Clone(row.Workflows)
	for i := range row.Subagents {
		row.Subagents[i].ToolUseID = s.ItemID(row.Subagents[i].ToolUseID)
	}
	for i := range row.Workflows {
		row.Workflows[i].ToolUseID = s.ItemID(row.Workflows[i].ToolUseID)
	}
	return row
}

// Span includes an empty bridge at a segment boundary. Never advance over a gap
// within a physical source, nor beyond a retired source's frozen line end.
func (s Segment) Span(from, through int) (int, int, error) {
	if from < 0 || through < from {
		return 0, 0, errors.New("invalid source span")
	}
	if s.FrozenEnd != nil {
		from, through = min(from, *s.FrozenEnd), min(through, *s.FrozenEnd)
	}
	a, err := s.Seq(from)
	if err != nil {
		return 0, 0, err
	}
	b, err := s.Seq(through)
	return a, b, err
}
