package manager

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/devices"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/quota"
	"github.com/shannon0321/jarvis/server/internal/usagesource"
)

const launcherQuotaWorkers = 4

type launcherQuotaAssistant interface {
	QuotaLaunchers(ctx context.Context) ([]assistant.QuotaLauncherInfo, bool)
	ReadLauncherQuota(ctx context.Context, name, machine string, refresh bool) (models.QuotaEntry, error)
}

type launcherQuotaExtensions interface {
	MatchingUsageExtension(base string) (extID, extName string, ok bool)
	HasQuotaExtension(base string) bool
	UsageQuery(ctx context.Context, id, launcher string) ([]byte, error)
}

type extUsageAdapter struct {
	matching func(string) (string, string, bool)
	hasQuota func(string) bool
	query    func(context.Context, string, string) ([]byte, error)
}

func (a extUsageAdapter) MatchingUsageExtension(base string) (string, string, bool) {
	return a.matching(base)
}

func (a extUsageAdapter) HasQuotaExtension(base string) bool { return a.hasQuota(base) }

func (a extUsageAdapter) UsageQuery(ctx context.Context, id, launcher string) ([]byte, error) {
	return a.query(ctx, id, launcher)
}

// readLauncherQuotas polls gateway launchers whose host matches a running usage or quota extension so their quota data
// feeds GET /api/v1/usage/windows automatically without manual manager.json configuration. Launchers whose gateway has
// no matching extension are skipped with zero network calls. Jobs interrupted or not started because ctx expired are
// returned with Skipped=true so previously cached accounts are preserved intact.
func readLauncherQuotas(
	ctx context.Context,
	svc launcherQuotaAssistant,
	ext launcherQuotaExtensions,
	skipUsageExtensions map[string]bool,
	now time.Time,
) ([]devices.LauncherQuotaGroup, bool) {
	if svc == nil || ext == nil {
		return nil, false
	}
	launchers, known := svc.QuotaLaunchers(ctx)
	if !known {
		return nil, false
	}
	type job struct {
		key     string
		info    assistant.QuotaLauncherInfo
		extID   string
		extName string
		useExt  bool
	}
	var jobs []job
	for _, l := range launchers {
		if extID, extName, ok := ext.MatchingUsageExtension(l.BaseURL); ok {
			if skipUsageExtensions[extID+"\x00"+l.Name] {
				continue // explicitly listed in manager.json (enabled or disabled)
			}
			jobs = append(jobs, job{key: "ext-auto:" + extID + ":" + l.Name, info: l, extID: extID, extName: extName, useExt: true})
			continue
		}
		if ext.HasQuotaExtension(l.BaseURL) {
			jobs = append(jobs, job{key: "launcher-quota:" + l.Name, info: l})
		}
	}
	if len(jobs) == 0 {
		return nil, true
	}

	// Pre-populate every job as Skipped=true so context expiration mid-poll never drops unpolled cached quotas.
	results := make([]devices.LauncherQuotaGroup, len(jobs))
	for i, j := range jobs {
		results[i] = devices.LauncherQuotaGroup{Key: j.key, Skipped: true}
	}

	workers := min(launcherQuotaWorkers, len(jobs))
	ch := make(chan int, len(jobs))
	for i := range jobs {
		ch <- i
	}
	close(ch)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range ch {
				if ctx.Err() != nil {
					return
				}
				j := jobs[idx]
				failedRow := func(sourceLabel, prob string) devices.LauncherQuotaGroup {
					sources := []string{}
					if sourceLabel != "" {
						sources = append(sources, sourceLabel)
					}
					return devices.LauncherQuotaGroup{
						Key:     j.key,
						Problem: prob,
						Accounts: []proto.UsageAccount{{
							Provider:  cmp.Or(j.info.Name, j.info.AgentType),
							Name:      cmp.Or(j.info.DisplayName, j.info.Name),
							SampledAt: now.UTC(),
							Sources:   sources,
							Launchers: []string{j.info.Name},
							Problem:   prob,
							Stale:     true,
							Pass:      true,
							Origin:    j.key + "#0",
						}},
					}
				}
				if j.useExt {
					sourceLabel := cmp.Or(j.extName, j.info.DisplayName, j.extID)
					raw, err := ext.UsageQuery(ctx, j.extID, j.info.Name)
					if err != nil {
						if ctx.Err() != nil {
							return
						}
						results[idx] = failedRow(sourceLabel, quotaErrorProblem(err))
						continue
					}
					res, err := usagesource.FromExtension(raw, now)
					if err != nil {
						results[idx] = failedRow(sourceLabel, "failed")
						continue
					}
					for n := range res.Accounts {
						a := &res.Accounts[n]
						a.Sources = []string{sourceLabel}
						if len(a.Launchers) == 0 {
							a.Launchers = []string{j.info.Name}
						}
						a.Ref = ""
						a.Origin = j.key + "#" + strconv.Itoa(n)
					}
					results[idx] = devices.LauncherQuotaGroup{Key: j.key, Accounts: res.Accounts}
					continue
				}

				entry, err := svc.ReadLauncherQuota(ctx, j.info.Name, j.info.Machine, false)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					results[idx] = failedRow(cmp.Or(j.info.DisplayName, j.info.Name), quotaErrorProblem(err))
					continue
				}
				if entry.Cause != nil {
					if ctx.Err() != nil {
						return
					}
					if entry.Unsupported() {
						results[idx] = devices.LauncherQuotaGroup{Key: j.key}
						continue
					}
					results[idx] = failedRow(cmp.Or(j.info.DisplayName, j.info.Name), quotaErrorProblem(entry.Cause))
					continue
				}
				accounts := quota.ReportToUsageAccounts(j.info.Name, j.info.DisplayName, j.info.AgentType, entry.Report, now)
				results[idx] = devices.LauncherQuotaGroup{Key: j.key, Accounts: accounts}
			}
		}()
	}
	wg.Wait()

	return results, true
}

func quotaErrorProblem(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "unreachable"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "401"), strings.Contains(msg, "403"), strings.Contains(msg, "unauthorized"), strings.Contains(msg, "forbidden"):
		return "rejected"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"), strings.Contains(msg, "offline"), strings.Contains(msg, "unreachable"), strings.Contains(msg, "connection refused"), strings.Contains(msg, "no such host"):
		return "unreachable"
	default:
		return "failed"
	}
}
