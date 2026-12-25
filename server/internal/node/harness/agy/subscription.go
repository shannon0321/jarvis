package agy

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxUsageOutputBytes = 1 << 20

// UsageCommand describes how to run the owner's Antigravity launcher to query quota usage.
type UsageCommand struct {
	Binary     string
	Args       []string
	Invocation string
	Dir        string
	Home       string
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

// ReadUsage invokes `agy usage --json` through the user's launcher without starting a conversation.
func ReadUsage(ctx context.Context, spec UsageCommand, now func() time.Time) (proto.UsageAccount, bool) {
	argv := buildUsageArgs(spec)
	if len(argv) == 0 {
		return proto.UsageAccount{}, false
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	if spec.Invocation != "" {
		osproc.SetMSYSCommandLine(cmd)
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return osproc.StopGroup(cmd.Process.Pid, true)
	}
	cmd.WaitDelay = time.Second
	cmd.Dir = spec.Dir
	cmd.Env = usageEnv(os.Environ(), runtime.GOOS, spec.Home)
	if spec.Invocation == "" && len(spec.Args) == 0 {
		var err error
		cmd.Env, err = launchpolicy.Apply(identity.HomeDir(), "agy", cmd.Env)
		if err != nil {
			return proto.UsageAccount{}, false
		}
	}
	out := &limitedBuffer{limit: maxUsageOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return proto.UsageAccount{}, false
	}
	if now == nil {
		now = time.Now
	}
	return ParseUsage(out.buf.Bytes(), now().UTC())
}

func buildUsageArgs(spec UsageCommand) []string {
	if spec.Binary == "" {
		return nil
	}
	if spec.Invocation != "" {
		return []string{spec.Binary, "-ic", spec.Invocation, "persona", "usage", "--json"}
	}
	argv := make([]string, 0, 1+len(spec.Args)+2)
	argv = append(argv, spec.Binary)
	argv = append(argv, spec.Args...)
	return append(argv, "usage", "--json")
}

func usageEnv(base []string, goos, home string) []string {
	overrides := []string{"AGY_ENABLE_HUB="}
	if goos == "darwin" && home != "" {
		pathVal := ""
		for _, entry := range base {
			if value, ok := strings.CutPrefix(entry, "PATH="); ok {
				pathVal = value
				break
			}
		}
		sep := string(os.PathListSeparator)
		parts := []string{}
		if pathVal != "" {
			parts = strings.Split(pathVal, sep)
		}
		for _, extra := range []string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".local", "share", "antigravity-cli", "bin"),
		} {
			if !slices.Contains(parts, extra) {
				parts = append(parts, extra)
			}
		}
		overrides = append(overrides, "PATH="+strings.Join(parts, sep))
	}
	return identity.Environment(base, overrides...)
}

type usageBucket struct {
	ID        string   `json:"id"`
	BucketID  string   `json:"bucketId"`
	ModelID   string   `json:"model_id"`
	ModelAlt  string   `json:"modelId"`
	Window    string   `json:"window"`
	Remaining *float64 `json:"remaining_fraction"`
	Reset     string   `json:"reset_time"`
	Disabled  bool     `json:"disabled"`
}

type usageResponse struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Buckets []usageBucket `json:"buckets"`
			Groups  []struct {
				Name    string        `json:"name"`
				Buckets []usageBucket `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// ParseUsage decodes the structured output of `agy usage --json`.
// An interactive shell launcher may print startup banners before the JSON payload,
// so if whole-body decoding fails we scan lines backwards for the JSON response object.
func ParseUsage(raw []byte, now time.Time) (proto.UsageAccount, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return proto.UsageAccount{}, false
	}
	if account, ok := parseUsageObject(trimmed, now); ok {
		return account, true
	}
	lines := bytes.Split(trimmed, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if account, ok := parseUsageObject(line, now); ok {
			return account, true
		}
	}
	return proto.UsageAccount{}, false
}

func parseUsageObject(raw []byte, now time.Time) (proto.UsageAccount, bool) {
	var resp usageResponse
	if json.Unmarshal(raw, &resp) != nil || resp.Status != "SUCCESS" || resp.Command.Name != "usage" {
		return proto.UsageAccount{}, false
	}
	nowUTC := now.UTC()
	type slot struct {
		minutes int
		model   string
	}
	seen := map[slot]bool{}
	var windows []proto.UsageWindow
	add := func(b usageBucket, groupName string) {
		if b.Disabled || b.Remaining == nil {
			return
		}
		rem := *b.Remaining
		if math.IsNaN(rem) || math.IsInf(rem, 0) || rem < 0 || rem > 1 {
			return
		}
		minutes := usageWindowMinutes(b.Window, cmp.Or(b.ID, b.BucketID))
		if minutes <= 0 {
			return
		}
		var resetsAt *time.Time
		if rawReset := strings.TrimSpace(b.Reset); rawReset != "" {
			parsed, err := time.Parse(time.RFC3339Nano, rawReset)
			if err != nil {
				return
			}
			// Epoch zero (1970-01-01T00:00:00Z) signals an untouched full window with no active reset clock.
			if parsed.Unix() > 0 {
				if !parsed.After(nowUTC) {
					return
				}
				utc := parsed.UTC()
				resetsAt = &utc
			}
		}
		model := strings.TrimSpace(cmp.Or(b.ModelID, b.ModelAlt, groupName))
		if len(model) > 256 {
			return
		}
		k := slot{minutes: minutes, model: model}
		if seen[k] {
			return
		}
		seen[k] = true
		used := math.Round((1-rem)*100*1e9) / 1e9
		used = min(100, max(0, used))
		windows = append(windows, proto.UsageWindow{
			Label:         proto.WindowLabel(minutes),
			WindowMinutes: minutes,
			UsedPercent:   used,
			ResetsAt:      resetsAt,
			Model:         model,
		})
	}
	for _, b := range resp.Command.Data.Buckets {
		add(b, "")
	}
	for _, group := range resp.Command.Data.Groups {
		name := strings.TrimSpace(group.Name)
		if name == "" || len(name) > 256 {
			continue
		}
		for _, b := range group.Buckets {
			add(b, name)
		}
	}
	if len(windows) == 0 {
		return proto.UsageAccount{}, false
	}
	sort.SliceStable(windows, func(i, j int) bool {
		if windows[i].WindowMinutes != windows[j].WindowMinutes {
			return windows[i].WindowMinutes < windows[j].WindowMinutes
		}
		return windows[i].Model < windows[j].Model
	})
	return proto.UsageAccount{
		Provider:  "agy",
		Name:      "Antigravity",
		Windows:   windows,
		SampledAt: nowUTC,
	}, true
}

func usageWindowMinutes(window, bucketID string) int {
	name := strings.ToLower(strings.TrimSpace(window))
	switch name {
	case "daily":
		return 24 * 60
	case "weekly":
		return 7 * 24 * 60
	case "five_hour", "fivehour":
		return 5 * 60
	}
	if len(name) > 1 {
		unit := map[byte]float64{'s': 1.0 / 60, 'm': 1, 'h': 60, 'd': 24 * 60, 'w': 7 * 24 * 60}
		if factor, ok := unit[name[len(name)-1]]; ok {
			n, err := strconv.ParseFloat(name[:len(name)-1], 64)
			minutes := n * factor
			if err == nil && !math.IsNaN(minutes) && !math.IsInf(minutes, 0) && minutes > 0 && minutes <= math.MaxInt32 && minutes == math.Trunc(minutes) {
				return int(minutes)
			}
		}
	}
	id := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(bucketID), "_", "-"))
	if strings.Contains(strings.ReplaceAll(id, "-", ""), "fivehour") {
		return 5 * 60
	}
	if strings.Contains(id, "weekly") {
		return 7 * 24 * 60
	}
	if strings.Contains(id, "daily") {
		return 24 * 60
	}
	for _, word := range strings.Split(id, "-") {
		switch word {
		case "5h":
			return 5 * 60
		case "7d", "week":
			return 7 * 24 * 60
		case "1d", "day":
			return 24 * 60
		}
	}
	return 0
}
