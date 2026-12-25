//go:build !linux && !darwin && !windows

package agyhost

func Run(string) error { return errUnsupported }

func spawn(string, string) (*Process, error) { return nil, errUnsupported }

func identify(int) string { return "" }

func ownedBy(int, record) bool { return false }
