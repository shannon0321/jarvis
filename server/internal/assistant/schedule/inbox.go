package schedule

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// checkInbox says whether m is an inbox setting the app may save.
func checkInbox(m string) error {
	switch m {
	case InboxOff, InboxEvery:
		return nil
	}
	return fmt.Errorf("放进收件箱 %q 不认识（\"\" 不放 / \"every\" 每次都放）", m) // i18n-ignore: an error for the app's log
}

// inboxArg is a scheduling tool's inbox argument: "off" (or empty) or "every".
func inboxArg(a string) (string, error) {
	switch a {
	case "", "off":
		return InboxOff, nil
	case InboxEvery:
		return a, nil
	}
	return "", fmt.Errorf("inbox %q: use \"off\" (nothing goes into the Inbox) or \"every\" (every run ends with a row)", a)
}

// inboxIn reads inbox off a request body: has says it was there. null or anything but a string is refused (400).
func inboxIn(raw map[string]json.RawMessage) (mode string, has bool, err error) {
	v, ok := raw["inbox"]
	if !ok {
		return "", false, nil
	}
	if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
		return "", true, errors.New(`放进收件箱不能是 null（"" 不放 / "every"）`) // i18n-ignore: an error for the app's log
	}
	if err := json.Unmarshal(v, &mode); err != nil {
		return "", true, fmt.Errorf("放进收件箱要是字符串: %v", err) // i18n-ignore: an error for the app's log
	}
	if mode == "off" {
		mode = InboxOff
	}
	return mode, true, checkInbox(mode)
}

// inboxModeText is how list_followups and the tools' answers say a task's inbox setting.
func inboxModeText(t Task) string {
	switch t.Inbox {
	case InboxEvery:
		return "every run ends with a row in the user's Inbox"
	}
	return "nothing goes into the Inbox"
}

const (
	InboxOff   = ""      // nothing (the default: a task from before this keeps behaving as it did)
	InboxEvery = "every" // every run ends with a row, made by the manager
)
