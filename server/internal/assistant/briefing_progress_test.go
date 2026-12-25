package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The "in progress" section of a briefing: the tasks whose Agents are working, with their stage.

func (e *briefRunEnv) working(id, title, stage string, age time.Duration, sessions *[]proto.Session) {
	session := "ag_" + id
	putTestTodo(e.s, &Todo{ID: id, Title: title, Origin: "conv1", Stage: stage, CreatedAt: time.Now().Add(-age),
		Agents: []TodoAgent{{MachineID: "server", SessionID: session}}})
	*sessions = append(*sessions, proto.Session{SessionID: session, State: proto.StateWorking, Status: proto.StatusWorking})
}

func TestBriefListsWhatIsInProgress(t *testing.T) {
	e := newBriefRunEnvWith(t, true, func(e *briefRunEnv) {
		var sessions []proto.Session
		for i := 0; i < 9; i++ {
			e.working(fmt.Sprintf("todo_w%d", i), fmt.Sprintf("在做的事%d", i), "develop", time.Duration(9-i)*time.Hour, &sessions)
		}
		todoEdit := e.s.todos.Edit()
		todoEdit.Item("todo_w0").Stage = "review"
		todoEdit.Close()
		putTestTodo(e.s, &Todo{ID: "todo_idle", Title: "没有 Agent 在做", Origin: "conv1"})
		e.f.setSessions("server", sessions...)
	})
	plain := e.s.briefPlainWithHeader(e.s.briefFactsAt(context.Background(), time.Now(), ""), "早报", "", "")
	at := func(want string) int {
		t.Helper()
		i := strings.Index(plain, want)
		if i < 0 {
			t.Fatalf("the plain briefing has no %q:\n%s", want, plain)
		}
		return i
	}
	if !(at("待验收（1）") < at("进行中（9）") && at("进行中（9）") < at("在做的事0") && at("在做的事0") < at("在做的事1")) {
		t.Errorf("the section is not last, longest running first:\n%s", plain)
	}
	at("还有 1 项")
	if strings.Contains(plain, "在做的事8") || strings.Contains(plain, "没有 Agent 在做") {
		t.Errorf("a ninth task or an idle one is listed:\n%s", plain)
	}
	var b briefBody
	if err := json.Unmarshal(e.briefItems()[0].Body, &b); err != nil {
		t.Fatal(err)
	}
	if b.ProgressTotal != 9 || len(b.Progress) != 8 || b.Progress[0].ID != "todo_w0" || b.Progress[0].Stage != "review" {
		t.Errorf("the brief item's progress: %d of %d, %+v", len(b.Progress), b.ProgressTotal, b.Progress)
	}
	sent, _ := e.f.lastSend(t)["text"].(string)
	if !strings.Contains(sent, "In progress: 9") || !strings.Contains(sent, "在做的事0 (stage: review)") {
		t.Errorf("the model is not told what is in progress:\n%s", sent)
	}
}

func TestBriefLeavesOutAnEmptyProgressSection(t *testing.T) {
	e := newBriefRunEnv(t, true)
	plain := e.s.briefPlainWithHeader(e.s.briefFactsAt(context.Background(), time.Now(), ""), "早报", "", "")
	if strings.Contains(plain, "进行中") {
		t.Fatalf("an empty section is in the plain briefing:\n%s", plain)
	}
}
