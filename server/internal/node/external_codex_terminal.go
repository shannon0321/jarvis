package node

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/backoff"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// The external terminal has to settle after a native dialog.
var codexStartPoll, codexDialogPause = 500 * time.Millisecond, time.Second

// Historical waiting IDs have no native transcript.
const codexWaitPrefix = "c0de0000-"

func isCodexWaitID(id string) bool { return len(id) == 36 && strings.HasPrefix(id, codexWaitPrefix) }

// codexWait is a Codex opened with no first message, until its thread is known.
// errCodexBoxLate: Codex runs in the new tab but its input box did not come up in time.
var errCodexBoxLate = errors.New("codex box late")

// codexLoadingRE: Codex 0.153 draws its input box before its model is known ("model:     loading" in the header).
var codexLoadingRE = lazyre.New(`(?m)^\W*(model|directory):\s+loading\b`)

// waitCodexBox waits for the input box of Codex to be offered, for at most maxWait.
// The folder trust dialog and an update offer are answered on the way as
// waitCodexThread does. nil once the box shows with the model known; errCodexBoxLate when codex runs but its box did
// not come in time; the launcher's failure (codex-start's line) at once.
func (n *Node) waitCodexBox(ctx context.Context, pane string, maxWait time.Duration) error {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(time.Until(deadline), codexStartPoll)):
		}
		text, err := n.readPane(ctx, pane, "visible", screen.DialogLines)
		if err != nil {
			continue
		}
		if i := strings.LastIndex(text, codexStartError); i >= 0 {
			return errors.New(strings.TrimSpace(strings.SplitN(text[i:], "\n", 2)[0]))
		}
		if n.answerCodexStartDialog(ctx, pane, text) {
			continue
		}
		if screen.ReadCodex(text).View == screen.CodexComposer && !codexLoadingRE.MatchString(text) {
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if agent, err := n.paneAgent(ctx, pane); err == nil && agent != nil && agent.Agent == "codex" {
		return errCodexBoxLate
	}
	args := i18n.Args{"seconds": maxWait.Seconds()}
	code := "codex_no_box"
	key := "node-codex-start.no_box"
	if adoptedPane(ctx) != nil { // Run Agent Here (#5504) leaves the user's pane open.
		code = "codex_no_box_here"
		key = "node-codex-start.no_box_here"
	}
	return refusal(code, i18n.T(i18n.Default, key, args), args)
}

// answerCodexStartDialog answers what Codex shows before its input box as the user would for a start they asked for:
// the folder is trusted (they chose it), an update offer is skipped — with Skip's own key only, never enter, which
// would take the highlighted "Update now" and run the installer. true when it pressed a key.
func (n *Node) answerCodexStartDialog(ctx context.Context, pane, text string) bool {
	if keys := codexTrustKeys(text); keys != nil {
		_ = n.sendKeys(ctx, pane, keys...)
		_ = backoff.Sleep(ctx, codexDialogPause)
		return true
	}
	if keys := codexSkipUpdateKeys(text); keys != nil {
		_ = n.sendKeys(ctx, pane, keys...)
		_ = backoff.Sleep(ctx, codexDialogPause)
		return true
	}
	return false
}

// Codex's own update offer has these three choices. Escape skips it independently
// of the highlighted choice or whether this CLI requires Enter after a number.
// Never type Enter here: the default choice runs the installer. Other dialogs,
// or an update offer quoted inside a composer, do not authorize any key.
func codexSkipUpdateKeys(text string) []string {
	plain := screen.Plain(text)
	view := screen.ReadCodex(text).View
	if !strings.Contains(plain, "Update available") ||
		(view != screen.CodexDialog && !(view == "" && strings.Contains(plain, "esc skip"))) {
		return nil
	}
	d := screen.ParseDialog(text)
	if d == nil || len(d.Options) != 3 {
		return nil
	}
	first := d.Options[0].Label
	if (first == "Update now" || strings.HasPrefix(first, "Update now (")) &&
		d.Options[1].Label == "Skip" && d.Options[2].Label == "Skip until next version" {
		return []string{"escape"}
	}
	return nil
}

// withParam is params with key set to value, for the calls that read their own fields from params (an @-quote's note
// in a message's text, session_mention.go); params as they are when they are no JSON object.
func withParam(params json.RawMessage, key string, value any) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(params, &m) != nil || m == nil {
		return params
	}
	m[key], _ = json.Marshal(value)
	b, err := json.Marshal(m)
	if err != nil {
		return params
	}
	return b
}
