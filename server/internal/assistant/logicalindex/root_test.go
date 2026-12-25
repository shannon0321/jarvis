package logicalindex

import (
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db"
)

func rowsOf(conversations ...db.LogicalConversation) Rows {
	return func() ([]db.LogicalConversation, Index, error) { return conversations, nil, nil }
}

func TestActiveOnSkipsAConversationOfTheMachineWithoutAnActiveSegment(t *testing.T) {
	t.Parallel()
	rows := rowsOf(
		db.LogicalConversation{MachineID: "other", SessionID: "a", Segments: []conversationlog.Segment{{MachineID: "x", SessionID: "a1", State: "active"}}},
		db.LogicalConversation{MachineID: "box", SessionID: "b", Segments: []conversationlog.Segment{{MachineID: "box", SessionID: "b", State: "retired"}}},
		db.LogicalConversation{MachineID: "box", SessionID: "c", Segments: []conversationlog.Segment{{MachineID: "laptop", SessionID: "c2", State: "active"}}},
	)
	if a, ok := ActiveOn(rows, "box"); !ok || a.MachineID != "laptop" || a.SessionID != "c2" {
		t.Fatalf("active segment on box = %+v, %t", a, ok)
	}
	if !Rooted(rows, "box") || Rooted(rows, "laptop") {
		t.Fatal("rooted machines are the conversations' own, never their segments'")
	}
}

func TestRowsThatCannotBeReadRootNothing(t *testing.T) {
	t.Parallel()
	failing := func() ([]db.LogicalConversation, Index, error) {
		return []db.LogicalConversation{{MachineID: "box", SessionID: "b"}}, nil, errors.New("store unavailable")
	}
	if _, ok := ActiveOn(failing, "box"); ok || Rooted(failing, "box") {
		t.Fatal("an unreadable index answered a conversation")
	}
}
