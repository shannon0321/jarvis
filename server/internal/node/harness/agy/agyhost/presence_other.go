//go:build !linux && !darwin && !windows

package agyhost

func presencePID(string) int { return 0 }
