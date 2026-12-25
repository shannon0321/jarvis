//go:build !darwin && !linux

package agy

func PresenceHeld(string, string) bool { return false }
