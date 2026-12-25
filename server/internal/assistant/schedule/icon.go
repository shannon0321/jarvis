package schedule

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// icons are the marks a task may carry in the apps' lists (Task.Icon): a morning, an evening or wrap-up, a report, a
// meeting, a review of to-dos, a check. A task without one is shown by its repeat.
var icons = []string{"sun", "moon", "read", "chat", "todo", "search"}

// defaultRoutineIcons are the marks of DefaultRoutines, by their stable ids (tasksFrom).
var defaultRoutineIcons = map[string]string{"morning": "sun", "evening": "moon"}

// iconArg is a scheduling tool's icon argument: one of icons.
func iconArg(a string) (string, error) {
	if slices.Contains(icons, a) {
		return a, nil
	}
	return "", fmt.Errorf("icon %q: use one of %s", a, strings.Join(icons, ", "))
}

// iconIn reads icon off a request body: has says it was there. Anything but one of icons is refused (400).
func iconIn(raw map[string]json.RawMessage) (icon string, has bool, err error) {
	v, ok := raw["icon"]
	if !ok {
		return "", false, nil
	}
	if bytes.Equal(bytes.TrimSpace(v), []byte("null")) || json.Unmarshal(v, &icon) != nil || !slices.Contains(icons, icon) {
		return "", true, i18n.Err("assistant-schedule.invalid_icon")
	}
	return icon, true, nil
}

// markDefaultRoutines gives the default routines of a task list saved before tasks had icons their marks, by id.
func markDefaultRoutines(tasks []Task) bool {
	changed := false
	for i := range tasks {
		if icon := defaultRoutineIcons[tasks[i].ID]; icon != "" && tasks[i].Icon == "" {
			tasks[i].Icon, changed = icon, true
		}
	}
	return changed
}
