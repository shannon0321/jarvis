package codex

import (
	"encoding/json"
	"time"
)

// RuntimeThreads reads the codex_thread of each session in a runtime.sessions push: session → thread.
func RuntimeThreads(params json.RawMessage, validSession func(string) bool) map[string]string {
	var p struct {
		Sessions []struct {
			SessionID   string `json:"session_id"`
			CodexThread string `json:"codex_thread"`
		} `json:"sessions"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	var out map[string]string
	for _, s := range p.Sessions {
		if IsUUID(s.CodexThread) && validSession(s.SessionID) {
			if out == nil {
				out = map[string]string{}
			}
			out[s.SessionID] = s.CodexThread
		}
	}
	return out
}

// PreferThreadClaim: of two sessions naming one Codex thread, a (last used at) is the one the thread is listed as.
func PreferThreadClaim(session string, live bool, at time.Time, previous string, previousLive bool, bt time.Time) bool {
	if live != previousLive {
		return live
	}
	if !at.Equal(bt) {
		return at.After(bt)
	}
	return session < previous
}
