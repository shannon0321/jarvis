package node

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type refusingTransport struct{ calls *int }

func (r refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*r.calls++
	return nil, errors.New("usage windows must not make a request of their own")
}

// A runtime that starts Agents through several launchers (the Claude companion: plain claude and a wrapper around it,
// each signed in to an account of its own) names the launcher in each report: every launcher keeps its own sample, the
// newest report of one never replaces another's, and the sample says which launcher it came from. Collecting them is
// bookkeeping only: no request leaves the node, whatever proxy the wrapper gives its agent.
func TestRuntimeUsageWindowsKeepsOneAccountPerLauncher(t *testing.T) {
	calls := 0
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = refusingTransport{&calls}
	t.Cleanup(func() { http.DefaultTransport = defaultTransport })

	n, _ := testNode(t)
	n.runtimes = newRuntimeRegistry()
	h := n.runtimes.add(nil)
	h.ready = true
	h.hello.Runtime = "claude"
	host := &RuntimeHost{reg: n.runtimes, node: n}
	now := time.Now().UTC().Truncate(time.Second)
	push := func(at time.Time, used float64, launchers ...string) {
		t.Helper()
		body, err := json.Marshal(proto.UsageAccount{Provider: "claude", Name: "Claude", SampledAt: at, Launchers: launchers,
			Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: used, ResetsAt: timePointer(now.Add(3 * time.Hour))}}})
		if err != nil {
			t.Fatal(err)
		}
		host.event(h, "usage.windows", body)
	}
	used := func() map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		for _, a := range n.usageSnapshot().Accounts {
			name := strings.Join(a.Launchers, ",")
			if want := "runtime:claude/" + name; a.SourceKey != want {
				t.Errorf("source key %q, want %q", a.SourceKey, want)
			}
			out[name] = a.Windows[0].UsedPercent
		}
		return out
	}

	push(now.Add(-time.Minute), 20, "claude")
	push(now.Add(-time.Minute), 70, "wrapped")
	if got := used(); len(got) != 2 || got["claude"] != 20 || got["wrapped"] != 70 {
		t.Fatalf("two launchers' accounts: %v", got)
	}
	push(now, 75, "wrapped")
	push(now.Add(-2*time.Minute), 5, "claude") // older than the kept one
	if got := used(); len(got) != 2 || got["claude"] != 20 || got["wrapped"] != 75 {
		t.Fatalf("after a newer wrapper report and an older plain one: %v", got)
	}
	for _, invalid := range [][]string{{"claude", "wrapped"}, {""}, {" wrapped"}, {"wrapped\n"}, {strings.Repeat("w", 65)}} {
		push(now, 99, invalid...)
	}
	if got := used(); len(got) != 2 || got["claude"] != 20 || got["wrapped"] != 75 {
		t.Fatalf("a report naming no plausible launcher was kept: %v", got)
	}
	if calls != 0 {
		t.Fatalf("usage collection sent %d HTTP requests", calls)
	}

	snap := n.usageSnapshot()
	if i := slices.IndexFunc(snap.Accounts, func(a proto.UsageNodeAccount) bool { return slices.Equal(a.Launchers, []string{"wrapped"}) }); i < 0 {
		t.Fatalf("the wrapper's sample does not name it: %+v", snap.Accounts)
	} else if body, _ := json.Marshal(snap.Accounts[i]); !strings.Contains(string(body), `"launchers":["wrapped"]`) {
		t.Fatalf("the node's answer leaves the launcher out: %s", body)
	}
}
