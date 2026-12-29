package terminal

import (
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

var ultracodeVersion = lazyre.New(`^v?\d+\.\d+\.\d+(?:[-+].*)?$`)

const UltracodeAgent = "claude"

// UltracodeRequires returns the minimum upgrade only for a known old CLI.
// An unrecognized version may try the command.
func UltracodeRequires(version string) string {
	min := [3]int{2, 1, 284}
	version = strings.TrimSpace(version)
	if ultracodeVersion.MatchString(version) &&
		!claudeplugin.VersionAtLeast(strings.TrimPrefix(strings.SplitN(version, "+", 2)[0], "v"), min) {
		return fmt.Sprintf("%d.%d.%d", min[0], min[1], min[2])
	}
	return ""
}

func UltracodeCommand(on bool) string {
	if on {
		return "/effort ultracode on"
	}
	return "/effort ultracode off"
}

type UltracodeRejection uint8

const (
	UltracodeNoRejection UltracodeRejection = iota
	UltracodeNeedsWorkflows
	UltracodeUnsupportedModel
	UltracodeInvalidCommand
)

type UltracodeObservation struct {
	Value     *bool
	Rejection UltracodeRejection
	Model     string
	Override  error
}

// ObserveUltracode reads only the response following the latest command echo.
func ObserveUltracode(shown string, on bool) UltracodeObservation {
	flat := strings.Join(strings.Fields(screen.Plain(shown)), " ")
	command := UltracodeCommand(on)
	i := strings.LastIndex(flat, command)
	if i < 0 {
		return UltracodeObservation{}
	}
	flat = flat[i+len(command):]
	switch {
	case strings.Contains(flat, "Ultracode needs dynamic workflows enabled"):
		return UltracodeObservation{Rejection: UltracodeNeedsWorkflows}
	case strings.Contains(flat, "Ultracode isn't available on "):
		_, after, _ := strings.Cut(flat, "Ultracode isn't available on ")
		model, _, _ := strings.Cut(after, ". ")
		return UltracodeObservation{Rejection: UltracodeUnsupportedModel, Model: strings.TrimSpace(model)}
	case strings.Contains(flat, "CLAUDE_CODE_EFFORT_LEVEL=") && strings.Contains(flat, "overrides"):
		if err := EffortOutcome(flat, "ultracode"); err != nil {
			return UltracodeObservation{Override: err}
		}
	case strings.Contains(flat, "Invalid argument"), strings.Contains(flat, "Usage: /effort"), strings.Contains(flat, "Usage: /ultracode"):
		return UltracodeObservation{Rejection: UltracodeInvalidCommand}
	}
	if strings.Contains(flat, "Ultracode on (this session only):") {
		on := true
		return UltracodeObservation{Value: &on}
	}
	if strings.Contains(flat, "Ultracode off.") {
		on := false
		return UltracodeObservation{Value: &on}
	}
	return UltracodeObservation{}
}
