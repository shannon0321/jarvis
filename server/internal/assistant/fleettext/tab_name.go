package fleettext

import (
	"strings"
	"unicode/utf8"
)

func statusRead(text string, err error) string {
	if err != nil {
		return err.Error()
	}
	return text
}

// CompactStatusTodos drops verbose indented notes lines and clips long rows for status readbacks.
func CompactStatusTodos(todos string) string {
	lines := strings.Split(todos, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "  notes:") {
			continue
		}
		if utf8.RuneCountInString(line) > 160 {
			r := []rune(line)
			line = string(r[:159]) + "…"
		}
		out = append(out, line)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func StatusReadback(agents, todos, machines string, todoErr, machineErr error) string {
	if todoErr == nil {
		todos = CompactStatusTodos(todos)
	}
	return "Agents\n" + agents + "\n\nOpen to-dos\n" + statusRead(todos, todoErr) +
		"\n\nComputers\n" + statusRead(machines, machineErr)
}
