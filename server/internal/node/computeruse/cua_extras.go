package computeruse

// The plugin cua's small settings (#1507): a sound on the Mac when the assistant
// clicks (none, foreground clicks only, or all of them), so whoever sits at it hears it working, and whether Cua
// Driver draws the agent's cursor.

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

// clicks counts the click steps of a run_steps call: all of them, and those delivered in the foreground. A step is
// `{"click": {…}}` or `{"tool": "click", "args": {…}}`. A run_script's clicks are inside its program and not counted.
func clicks(tool string, args map[string]any) (all, foreground int) {
	if tool != "run_steps" {
		return 0, 0
	}
	steps, _ := args["steps"].([]any)
	for _, s := range steps {
		step, _ := s.(map[string]any)
		name, _ := step["tool"].(string)
		a, _ := step["args"].(map[string]any)
		if name == "" {
			for _, t := range [...]string{"click", "double_click", "right_click"} {
				if v, ok := step[t]; ok {
					name = t
					a, _ = v.(map[string]any)
					break
				}
			}
		}
		if !isClickTool(name) {
			continue
		}
		all++
		if a["delivery_mode"] == "foreground" {
			foreground++
		}
	}
	return all, foreground
}

func isClickTool(name string) bool {
	for _, t := range [...]string{"click", "double_click", "right_click"} {
		if name == t {
			return true
		}
	}
	return false
}

// playClicks plays the click sound once for a call that clicks, as the plugin's click_sound says: "foreground" for
// foreground clicks only, "all" for any. Once a call: its steps run inside Cua Driver in one go.
func (d *Service) playClicks(mode, tool string, args map[string]any) bool {
	if d.installOS != "darwin" || (mode != "foreground" && mode != "all") {
		return false
	}
	all, foreground := clicks(tool, args)
	if (mode == "all" && all == 0) || (mode == "foreground" && foreground == 0) {
		return false
	}
	cmd := exec.Command(d.afplayPath, d.clickSoundFile)
	if cmd.Start() != nil {
		return false
	}
	go func() { _ = cmd.Wait() }()
	return true
}

// cuaDaemonArgs is the running Cua Driver daemon's command line (`ps`), or false when none runs.
func runningCuaDaemon(ctx context.Context) (string, bool) {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "args=").Output()
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "/cua-driver serve") {
			return line, true
		}
	}
	return "", false
}

// setCursor (computer.cursor): Cua Driver draws the agent's cursor, or not. The overlay is the daemon's, set when it
// starts, so a running daemon the other way is stopped and started again (interrupting whatever it was doing); one
// that does not run starts the right way when next needed (startCua).
func (d *Service) SetCursor(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		On bool `json:"on"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if p.On && !d.cursorOff.Load() {
		return map[string]any{"restarted": false}, nil // never turned off here
	}
	d.cursorOff.Store(!p.On)
	bin := d.cuaBin()
	if d.installOS != "darwin" || bin == "" {
		return map[string]any{"restarted": false}, nil
	}
	args, running := d.cuaDaemonArgs(ctx)
	if !running || strings.Contains(args, "--no-overlay") == !p.On {
		return map[string]any{"restarted": false}, nil
	}
	_, _ = cuaRun(ctx, bin, "stop")
	for deadline := d.now().Add(10 * time.Second); d.now().Before(deadline); {
		if _, still := d.cuaDaemonArgs(ctx); !still {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	d.startCua(ctx, bin)
	return map[string]any{"restarted": true}, nil
}
