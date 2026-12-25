package terminal

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

var ultracodeVersion = lazyre.New(`^v?\d+\.\d+\.\d+(?:[-+].*)?$`)

// UltracodeVersionTooOld rejects known unsupported native versions.
func UltracodeVersionTooOld(version string) bool {
	version = strings.TrimSpace(version)
	return ultracodeVersion.MatchString(version) &&
		!claudeplugin.VersionAtLeast(strings.TrimPrefix(strings.SplitN(version, "+", 2)[0], "v"), [3]int{2, 1, 284})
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
