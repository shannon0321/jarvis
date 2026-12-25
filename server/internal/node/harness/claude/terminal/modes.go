package terminal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/screen"
)

// tuiFooterLines returns the lines under a real input box's bottom rule, or nil when no composer is visible. Two
// rules alone are not enough: question and permission dialogs draw them too, and their hints are not permission modes.
func tuiFooterLines(text string) []string {
	lines := strings.Split(text, "\n")
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "──") {
			end = i
			break
		}
	}
	if end < 1 {
		return nil
	}
	start := -1
	for i := end - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "──") {
			start = i
			break
		}
	}
	if start < 0 || start+1 >= end {
		return nil
	}
	prompt := strings.TrimSpace(lines[start+1])
	if !strings.HasPrefix(prompt, "❯") && !strings.HasPrefix(prompt, "!") {
		return nil
	}
	if screen.ParseDialog(text) != nil {
		return nil
	}
	return lines[end+1:]
}

// ComposerVisible reports whether the input box's bottom rule is visible, even when a draft or dialog hides the
// idle hint that would identify a specific mode.
func ComposerVisible(screen string) bool {
	return tuiFooterLines(screen) != nil
}

// Mode reads the permission mode off the TUI's footer: the lines under the input box's bottom rule.
func Mode(screen string) string {
	for _, l := range tuiFooterLines(screen) {
		switch {
		case strings.Contains(l, "accept edits on"):
			return "acceptEdits"
		case strings.Contains(l, "plan mode on"):
			return "plan"
		case strings.Contains(l, "auto mode on"):
			return "auto"
		case strings.Contains(l, "don't ask"):
			return "dontAsk"
		case strings.Contains(l, "bypass permissions on"):
			return "bypassPermissions"
		case strings.Contains(l, "manual mode on"), strings.Contains(l, "? for shortcuts"):
			return "default"
		}
	}
	return ""
}

// SetMode presses shift+tab until the footer shows the wanted mode.
func (t *Terminal) SetMode(ctx context.Context, pane, mode string) error {
	// Five modes can be available on a session started with Bypass Permissions.
	for range 6 {
		screen, err := t.panes.Read(ctx, pane, "visible", 60)
		if err != nil {
			return err
		}
		cur := Mode(screen)
		if cur == mode {
			return nil
		}
		if cur == "" {
			return fmt.Errorf("终端里没看到 Claude Code 的输入框（可能有对话框挡着）")
		}
		if err := t.panes.Keys(ctx, pane, "shift+tab"); err != nil {
			return err
		}
		t.clock.Sleep(350 * time.Millisecond)
	}
	if mode == "bypassPermissions" {
		return fmt.Errorf("「全部放行」只能在新开 Agent 时选，运行中切不过去")
	}
	return fmt.Errorf("切换权限模式没成功：终端里循环一圈也没出现 %s", mode)
}
