package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Inspect the session.send payload, not just a directly rendered template. The prompt is English whatever the
// owner's locale is.
func TestWakeUsesOwnerLanguageAtDelivery(t *testing.T) {
	for _, tc := range []struct{ locale, want string }{
		{"en", "Persona is waking you"}, {"zh-Hans", "Persona is waking you"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			s, f := workService(t)
			f.hello.Locale = tc.locale
			c := stopped("s1", "Waiting for the sample build.")
			f.setSessions("box", c)
			seedWorkWake(t, s, c, "Waiting for the build", "sample build", "read the result", 5*time.Minute)
			s.workTick(context.Background(), time.Now().Add(6*time.Minute))
			got := f.sentToAgents()
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("session.send language %s: %q", tc.locale, got)
			}
			text := strings.TrimPrefix(got[0], "s1: ")
			in := prompts.ParseInjected(text)
			if in == nil || in.State != "wake" || in.Title != "sample build" {
				t.Fatalf("delivered wake metadata: %+v", in)
			}
		})
	}
}

func TestGoldenLocalizedAgentWake(t *testing.T) {
	for _, tc := range []struct{ lang, suffix string }{{"English", "en"}} {
		for _, variant := range []struct {
			name string
			wake agentWake
		}{
			{"timer", agentWake{Attempt: 2, Wait: "sample build", Then: "read the result"}},
			{"agent", agentWake{Attempt: 1, Wait: "sample worker", Then: "review", Agent: "Sample worker", AgentLine: "The report is ready."}},
			{"approved", agentWake{Attempt: 1, Wait: "checks", Then: "publish sample", Approved: "publish sample"}},
		} {
			variant.wake.Language = tc.lang
			golden(t, "agent_wake."+variant.name+"."+tc.suffix, renderWake(variant.wake))
		}
	}
}
