package schedule

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func (t Task) PushesOnlyAsked() bool { return t.AgentTarget != nil && t.Push == PushAsked }

// checkPush says whether p is a push the app may save.
func checkPush(p string) error {
	switch p {
	case PushEvery, PushAsked:
		return nil
	}
	return i18n.Err("assistant-schedule.invalid_push")
}

// pushArg is a scheduling tool's push argument: "every" (or empty) or "asked".
func pushArg(a string) (string, error) {
	switch a {
	case "", "every":
		return PushEvery, nil
	case PushAsked:
		return PushAsked, nil
	}
	return "", fmt.Errorf("push %q: use \"every\" (notify on each run) or \"asked\" (a targeted Agent reports a result or returns a final reply)", a)
}

// pushText is how list_followups and the tools' answers say a task's push.
func pushText(t Task) string {
	if t.AgentTarget != nil {
		if t.PushesOnlyAsked() {
			return "pushes when the Agent reports a result or returns a final reply"
		}
		return "each run's Agent summary is pushed to the user"
	}
	return "each run's answer is pushed to the user"
}

// pushIn reads push off a request body: has says it was there. null or anything but a string is refused (400), not
// taken for "every".
func pushIn(raw map[string]json.RawMessage) (push string, has bool, err error) {
	v, ok := raw["push"]
	if !ok {
		return "", false, nil
	}
	if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		return "", true, i18n.Err("assistant-schedule.invalid_push")
	}
	if err := json.Unmarshal(v, &push); err != nil {
		return "", true, i18n.Err("assistant-schedule.invalid_push")
	}
	return push, true, checkPush(push)
}

// IsolateScheduledConversation keeps recurring runs out of the main chat.
func IsolateScheduledConversation(t *Task, mayBeMain func(string) bool) {
	if t.SessionID != "" && t.Repeat != RepeatOnce && mayBeMain(t.SessionID) {
		t.SessionID = ""
	}
}

const (
	PushEvery = ""
	PushAsked = assistantwire.PushAsked
)
