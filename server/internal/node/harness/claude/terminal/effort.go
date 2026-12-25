package terminal

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// EffortInput opens the picker through the terminal host while protecting any draft.
type EffortInput interface {
	HasDraft(context.Context, string) (bool, error)
	CanTypeText(string) bool
	Prompt(context.Context, string, string) error
	Text(context.Context, string, string) error
}

// effortPickerDefault is the hint under the picker's marker when it is on the model's default level.
const effortPickerDefault = "The default effort for this model"

// PromptEmpty reports whether nothing is typed in the TUI's input box (the hint text on a fresh session counts as
// empty), so the /effort command is not appended to someone's draft.
func PromptEmpty(screen string) bool {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if rest, ok := strings.CutPrefix(t, "❯"); ok {
			rest = strings.TrimSpace(rest)
			return rest == "" || strings.HasPrefix(rest, `Try "`)
		}
	}
	return false
}

// SetEffort opens the /effort picker, moves to the level and confirms it for this session. Three pickers exist: the
// older list ("for this session only", "s" picks it for the session); from Claude Code 2.1.2xx a slider
// ("←/→ to adjust · Enter to confirm") whose leftmost stop is low and that confirms with Enter; and from 2.1.330 the
// slider whose Enter saves the level as the default for new sessions, where "s" keeps it to this session (#13534).
func (t *Terminal) SetEffort(ctx context.Context, pane, effort string, input EffortInput) error {
	draft, err := input.HasDraft(ctx, pane)
	if err != nil {
		return err
	}
	if draft {
		return fmt.Errorf("终端的输入框里有还没发出的文字，先在电脑上处理掉再改思考强度")
	}
	if !input.CanTypeText(pane) { // a host that types only whole submissions (herdr-core): the command is one
		if err := input.Prompt(ctx, pane, "/effort"); err != nil {
			return err
		}
	} else {
		if err := input.Text(ctx, pane, "/effort"); err != nil {
			return err
		}
		t.clock.Sleep(300 * time.Millisecond)
		if err := t.panes.Keys(ctx, pane, "enter"); err != nil {
			return err
		}
	}
	picker := ""
	for range 15 {
		t.clock.Sleep(200 * time.Millisecond)
		if s, err := t.panes.Read(ctx, pane, "visible", 60); err == nil {
			if picker = effortPicker(s); picker != "" {
				break
			}
		}
	}
	if picker == "" {
		_ = t.panes.Keys(ctx, pane, "esc")
		return fmt.Errorf("没打开思考强度的选择器（这个 Claude Code 版本可能不支持 /effort）")
	}
	if effort == "auto" {
		if err := t.pickDefaultEffort(ctx, pane); err != nil {
			_ = t.panes.Keys(ctx, pane, "esc")
			return err
		}
	} else if err := t.panes.Keys(ctx, pane, effortPickerKeys(effort)...); err != nil {
		return err
	}
	t.clock.Sleep(150 * time.Millisecond)
	confirm := "s"
	if picker == "slider" {
		confirm = "enter"
	}
	if err := t.panes.Keys(ctx, pane, confirm); err != nil {
		return err
	}
	for range 15 {
		t.clock.Sleep(200 * time.Millisecond)
		s, err := t.panes.Read(ctx, pane, "visible", 60)
		if err == nil && effortPicker(s) == "" {
			return EffortOutcome(s, effort)
		}
	}
	_ = t.panes.Keys(ctx, pane, "esc")
	return fmt.Errorf("思考强度的选择器没有关闭，已取消")
}

// effortPickerKeys moves the /effort picker from wherever it opened to a level: all the way left, then right.
// From the left end (low) one stop right per level; the slider has stops past max (ultracode), so 6 lefts reach low.
func effortPickerKeys(effort string) []string {
	keys := []string{"left", "left", "left", "left", "left", "left"}
	for range slices.Index(proto.EffortLevels, effort) {
		keys = append(keys, "right")
	}
	return keys
}

// pickDefaultEffort walks the open /effort picker from the left until its marker is on the model's default level
// (the picker shows effortPickerDefault under it). That is auto for this session, without `/effort auto` clearing
// the saved default for new sessions; it stays at that level if the session later switches models.
func (t *Terminal) pickDefaultEffort(ctx context.Context, pane string) error {
	if err := t.panes.Keys(ctx, pane, effortPickerKeys(proto.EffortLevels[0])...); err != nil {
		return err
	}
	for i := range proto.EffortLevels {
		if i > 0 {
			if err := t.panes.Keys(ctx, pane, "right"); err != nil {
				return err
			}
		}
		t.clock.Sleep(200 * time.Millisecond)
		s, err := t.panes.Read(ctx, pane, "visible", 60)
		if err != nil {
			return err
		}
		if strings.Contains(s, effortPickerDefault) {
			return nil
		}
	}
	return fmt.Errorf("思考强度的选择器里没找到模型的默认档位（可能被组织设置覆盖了），已取消")
}

// effortPicker says which /effort picker is on screen: "list" and "session-slider" confirm for this session with "s",
// "slider" with Enter; "" is none. Claude Code 2.1.330's slider footer says "s to use this session only" where Enter
// would save the level as the default, and Enter itself says "use this session only" when that is all it does (no
// "s" then). A narrow pane wraps the footer, so it is read with the lines joined.
func effortPicker(screen string) string {
	flat := strings.Join(strings.Fields(screen), " ")
	switch {
	case strings.Contains(flat, "for this session only"):
		return "list"
	case !strings.Contains(flat, "Effort") || !strings.Contains(flat, "adjust"):
		return ""
	case effortSessionKey.MatchString(flat):
		return "session-slider"
	case strings.Contains(flat, "Enter to confirm") || strings.Contains(flat, "use this session only") || effortSaveKey.MatchString(flat):
		return "slider"
	}
	return ""
}

// effortSessionKey: the 2.1.330+ slider's footer hint that "s" keeps the level to this session ("s to use this session
// only", with or without the "to"). effortSaveKey: its Enter hint when Enter saves the level as the default.
var (
	effortSessionKey = lazyre.New(`(?i)(?:^|[\s·(])s (?:to )?use this session only`)
	effortSaveKey    = lazyre.New(`(?i)\benter (?:to )?save\b`)
)

// EffortOutcome reads what Claude Code printed once the picker closed. An effort set in the environment
// (CLAUDE_CODE_EFFORT_LEVEL: the env block of Claude's settings.json, or a launcher) wins over the session's: say so
// instead of claiming it changed. Auto lands on whichever level is the model's default, so any level counts.
func EffortOutcome(screen, effort string) error {
	flat := strings.Join(strings.Fields(screen), " ")
	if i := strings.LastIndex(flat, "CLAUDE_CODE_EFFORT_LEVEL="); i >= 0 {
		v := strings.TrimRight(strings.Fields(flat[i+len("CLAUDE_CODE_EFFORT_LEVEL="):] + " ")[0], ".,;:")
		if v != effort && strings.Contains(flat[i:], "overrides") {
			return fmt.Errorf("这台电脑设了 CLAUDE_CODE_EFFORT_LEVEL=%s（Claude 的 settings.json 的 env 或启动器里），它优先于会话里改的值，要改得先去掉它", v)
		}
	}
	if effort == "auto" {
		if strings.Contains(flat, "effort level to ") {
			return nil
		}
	} else if strings.Contains(flat, "effort level to "+effort) || strings.Contains(flat, "● "+effort+" ") || strings.Contains(flat, "◈ "+effort+" ") {
		return nil
	}
	return fmt.Errorf("思考强度可能没改成 %s，请在终端里确认", effort)
}
