package main

import (
	"strings"
	"testing"
)

func TestCombinedEntryPreservesResidentIdentity(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]string{
		"node --service": "", "node --attach --supervised": "", "node runner": "",
		"node sign-install": "", "node-update-check": "", "node-update-watch": "",
		"version -v": "", "hub tailcat-key": "", "knowledge": "",
		"node --stdio": "node", "hook": "node", "tty-exec -- example": "node",
		"mcp": "node", "ask": "node", "launch example": "node",
		"manager status": "manager", "assistant": "manager", "hub run": "hub",
	} {
		if role := commandRole(strings.Fields(line)); role != want {
			t.Errorf("%s routed to %q, want %q", line, role, want)
		}
	}
}
