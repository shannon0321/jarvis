package agyruntime

import "testing"

// An assistant conversation's server is started as one, so the host can confine its skills (skillscope); a worker's
// is not, whatever the node's setting.
func TestOnlyAnAssistantSessionsServerIsStartedAsTheAssistants(t *testing.T) {
	r := newTestRuntime(t, RuntimeConfig{})
	for _, tc := range []struct {
		assistant, main bool
	}{{true, true}, {true, false}, {false, false}} {
		var s row
		s.Assistant, s.Main = tc.assistant, tc.main
		if got := r.profileFor(s).Assistant; got != tc.assistant {
			t.Errorf("%+v: started as the assistant's = %v", tc, got)
		}
	}
}
