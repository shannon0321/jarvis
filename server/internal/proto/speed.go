package proto

import "slices"

// Speeds are explicit start choices. Only an empty speed inherits the next default.
var Speeds = []string{"standard", "fast", "ultrafast"}

// ValidSpeed reports whether speed is an omitted or known Agent start speed.
func ValidSpeed(speed string) bool { return speed == "" || slices.Contains(Speeds, speed) }

// FasterSpeed reports whether speed asks for a billable faster start rather than
// the launcher's own setting.
func FasterSpeed(speed string) bool { return speed == "fast" || speed == "ultrafast" }

// SpeedSupported reports whether an agent can apply speed at a new terminal
// start. Other agents and every standard start need no speed-specific handling.
func SpeedSupported(agent, speed string) bool {
	if !FasterSpeed(speed) {
		return true
	}
	switch agent {
	case "claude":
		return speed == "fast"
	case "codex":
		return true
	default:
		return false
	}
}
