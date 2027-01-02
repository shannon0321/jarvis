package manager

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/devices"
	"github.com/shannon0321/jarvis/server/internal/quota"
)

type fakeQuotaAssistant struct {
	mu        sync.Mutex
	launchers []assistant.QuotaLauncherInfo
	known     bool
	entries   map[string]models.QuotaEntry
	errs      map[string]error
	calls     []string
}

func (f *fakeQuotaAssistant) QuotaLaunchers(context.Context) ([]assistant.QuotaLauncherInfo, bool) {
	return f.launchers, f.known
}

func (f *fakeQuotaAssistant) ReadLauncherQuota(_ context.Context, name, _ string, _ bool) (models.QuotaEntry, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
	if err, ok := f.errs[name]; ok {
		return models.QuotaEntry{}, err
	}
	return f.entries[name], nil
}

func TestReadLauncherQuotasAutoWiresUsageAndQuotaExtensionsAndSkipsUnmatched(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	future := now.Add(4 * time.Hour)
	ratio := 0.42

	svc := &fakeQuotaAssistant{
		known: true,
		launchers: []assistant.QuotaLauncherInfo{
			{Name: "gw-ext", DisplayName: "Pool Ext", AgentType: "claude", BaseURL: "https://pool.example.com/v1"},
			{Name: "gw-explicit", DisplayName: "Already Configured", AgentType: "claude", BaseURL: "https://pool.example.com/v1"},
			{Name: "gw-quota", DisplayName: "Team Quota", AgentType: "claude", BaseURL: "https://quota.example.com/v1"},
			{Name: "gw-fail", DisplayName: "Flaky Quota", AgentType: "claude", BaseURL: "https://quota.example.com/v1"},
			{Name: "gw-plain", DisplayName: "No Extension", AgentType: "claude", BaseURL: "https://plain.example.com/v1"},
		},
		entries: map[string]models.QuotaEntry{
			"gw-quota": {
				Report: quota.Report{
					Gateway:     "team-gw",
					GatewayName: "Team Gateway",
					CheckedAt:   now,
					Budget:      []quota.Window{{Label: "5h", UsedRatio: &ratio, ResetsAt: &future}},
				},
			},
			"gw-fail": {
				Cause: errors.New("HTTP 401 unauthorized"),
			},
		},
	}

	var usageMu sync.Mutex
	var usageQueries []string
	ext := extUsageAdapter{
		matching: func(base string) (string, string, bool) {
			if base == "https://pool.example.com/v1" {
				return "pool-ext", "Pool Extension", true
			}
			return "", "", false
		},
		hasQuota: func(base string) bool {
			return base == "https://quota.example.com/v1"
		},
		query: func(_ context.Context, id, launcher string) ([]byte, error) {
			usageMu.Lock()
			usageQueries = append(usageQueries, id+":"+launcher)
			usageMu.Unlock()
			return json.RawMessage(`{"accounts":[
				{"provider":"claude","name":"Seat 1","windows":[{"label":"5h","used_percent":55}]},
				{"provider":"claude","name":"Seat 2","windows":[{"label":"5h","used_percent":20}]}
			]}`), nil
		},
	}

	skip := map[string]bool{"pool-ext\x00gw-explicit": true}
	got, known := readLauncherQuotas(context.Background(), svc, ext, skip, now)
	if !known {
		t.Fatal("expected known=true")
	}
	if !slices.Equal(usageQueries, []string{"pool-ext:gw-ext"}) {
		t.Fatalf("usageQueries = %v, want only non-explicit pool-ext:gw-ext", usageQueries)
	}
	if slices.Contains(svc.calls, "gw-plain") {
		t.Fatalf("unmatched gateway was polled: %v", svc.calls)
	}
	if len(got) != 3 {
		t.Fatalf("groups = %+v, want 3 (ext + quota + fail)", got)
	}
	byKey := map[string]devices.LauncherQuotaGroup{}
	for _, g := range got {
		byKey[g.Key] = g
	}
	extGroup := byKey["ext-auto:pool-ext:gw-ext"]
	if extGroup.Skipped || extGroup.Problem != "" || len(extGroup.Accounts) != 2 || extGroup.Accounts[0].Windows[0].UsedPercent != 55 || !slices.Equal(extGroup.Accounts[0].Sources, []string{"Pool Extension"}) {
		t.Errorf("ext group = %+v", extGroup)
	}
	quotaGroup := byKey["launcher-quota:gw-quota"]
	if quotaGroup.Skipped || quotaGroup.Problem != "" || len(quotaGroup.Accounts) != 1 || quotaGroup.Accounts[0].Provider != "team-gw" || quotaGroup.Accounts[0].Windows[0].UsedPercent != 42 {
		t.Errorf("quota group = %+v", quotaGroup)
	}
	failGroup := byKey["launcher-quota:gw-fail"]
	if failGroup.Skipped || failGroup.Problem != "rejected" {
		t.Errorf("fail group = %+v, want Problem=rejected", failGroup)
	}
}

func TestReadLauncherQuotasMarksContextCancelledJobsAsSkipped(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())

	svc := &fakeQuotaAssistant{
		known: true,
		launchers: []assistant.QuotaLauncherInfo{
			{Name: "gw-ext", DisplayName: "Pool Ext", AgentType: "claude", BaseURL: "https://pool.example.com/v1"},
			{Name: "gw-quota", DisplayName: "Team Quota", AgentType: "claude", BaseURL: "https://quota.example.com/v1"},
		},
		errs: map[string]error{"gw-quota": context.Canceled},
	}
	ext := extUsageAdapter{
		matching: func(base string) (string, string, bool) {
			if base == "https://pool.example.com/v1" {
				return "pool-ext", "Pool Extension", true
			}
			return "", "", false
		},
		hasQuota: func(base string) bool { return base == "https://quota.example.com/v1" },
		query: func(c context.Context, _, _ string) ([]byte, error) {
			cancel()
			return nil, c.Err()
		},
	}

	got, known := readLauncherQuotas(ctx, svc, ext, nil, now)
	if !known || len(got) != 2 {
		t.Fatalf("known=%v groups=%+v", known, got)
	}
	for _, g := range got {
		if !g.Skipped || g.Problem != "" {
			t.Errorf("cancelled job %q = %+v, want Skipped=true Problem=\"\"", g.Key, g)
		}
	}
}
