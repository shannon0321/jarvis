package devices

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Capacity for the scheduler (analysis direction "account-pool capacity in Agent scheduling",
// docs/server/usage-windows.md "Account-pool gateways"). The manager already holds, in memory, everything this
// needs: the gateways' account list (schedulable, cooldown, status) and the merged subscription windows the
// computers and gateways reported. Nothing here asks a gateway or a machine, and no credential or gateway-side
// account id leaves the manager: the view is keyed by upstream provider only.

// capacityAccount is one account's scheduling-relevant state.
type capacityAccount struct {
	available bool
	stale     bool
	// recovery is when the account may take work again (a cooldown end or a window reset); nil when it is available
	// or no time is known.
	recovery *time.Time
}

// buildCapacitySnapshot derives the scheduler view from the gateway inventory and the merged sidebar windows.
// Gateway accounts are counted from the inventory, which is authoritative for them; a sidebar account a gateway of the
// inventory saw is therefore skipped, so the same account is never counted twice. The computers' other accounts (Local)
// fill the rest, also one that a source without an inventory reports. Prepaid balance rows (#11825) are skipped: their provider
// has no rate-limit window and an amount of money is not the capacity a scheduler waits on. Pure: the clock is
// passed in and there is no I/O.
func buildCapacitySnapshot(inv proto.GatewayAccounts, usage []proto.UsageAccount, now time.Time) proto.CapacitySnapshot {
	byProvider := map[string][]capacityAccount{}
	add := func(provider string, a capacityAccount) {
		if provider = proto.UsageProvider(provider); provider != "" {
			byProvider[provider] = append(byProvider[provider], a)
		}
	}

	for _, g := range inv.Accounts {
		a := capacityAccount{stale: g.Stale}
		cooling := g.CooldownUntil != nil && g.CooldownUntil.After(now)
		// Schedulable is the gateway's own verdict; a disabled account is switched off on purpose and never takes
		// work, and a cooldown still in the future is not over.
		a.available = g.Schedulable && g.Status != "disabled" && !cooling
		if !a.available {
			// Quarantined, refresh_required…: nothing says when, and a window's reset would not end it.
			if at := quotaAccountRecovery(g, now); !at.IsZero() {
				a.recovery = &at
			} else if cooling {
				a.recovery = g.CooldownUntil
			}
		}
		add(g.Provider, a)
	}

	for _, u := range usage {
		if len(u.Sources) > 0 && (!u.Local || slices.ContainsFunc(u.Sources, func(name string) bool {
			return slices.ContainsFunc(inv.Sources, func(s proto.GatewaySource) bool { return s.Name == name })
		})) {
			continue // counted from the inventory, or a gateway's own account no computer here is signed in to
		}
		if isBalanceSample(u) {
			// A prepaid balance is money, not rate-limit capacity: a genuine zero, a rejected key or a failed first
			// read must not count as an available account and quiet a saturated provider (#11825).
			continue
		}
		exhausted, reset := planExhausted(u, now)
		add(u.Provider, capacityAccount{stale: u.Stale, available: !exhausted, recovery: reset})
	}

	ids := make([]string, 0, len(byProvider))
	for id := range byProvider {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := proto.CapacitySnapshot{CheckedAt: now.UTC(), Providers: make([]proto.ProviderCapacity, 0, len(ids))}
	for _, id := range ids {
		accounts := byProvider[id]
		p := proto.ProviderCapacity{Provider: id, Accounts: len(accounts), Stale: true}
		for _, a := range accounts {
			if a.available {
				p.Available++
			}
			if !a.stale {
				p.Stale = false
			}
			if a.recovery != nil && (p.EarliestRecovery == nil || a.recovery.Before(*p.EarliestRecovery)) {
				t := *a.recovery
				p.EarliestRecovery = &t
			}
		}
		out.Providers = append(out.Providers, p)
	}
	return out
}

// planExhausted says whether a plan window (not a per-model one) of the account is fully used, and when the last of
// those resets: it takes work again when none is left. As quotaAccountRecovery has it for a gateway's account, one
// exhausted window whose reset nobody knows leaves the recovery unknown (nil). A per-model allowance running out does
// not exhaust the account, matching mostUsed in usagewindows.go.
func planExhausted(a proto.UsageAccount, now time.Time) (exhausted bool, recovery *time.Time) {
	known := true
	for _, w := range a.Windows {
		if w.Model != "" || w.UsedPercent < 100 || w.ResetsAt != nil && !w.ResetsAt.After(now) {
			continue
		}
		exhausted = true
		if w.ResetsAt == nil {
			known = false
		} else if recovery == nil || w.ResetsAt.After(*recovery) {
			recovery = w.ResetsAt
		}
	}
	if !known {
		return exhausted, nil
	}
	return exhausted, recovery
}

// CapacitySnapshot is the scheduler's account-pool view, built from the gateways' inventory and the merged usage
// windows. The windows come through usageWin.poll's own short, single-flight cache, so this does not hammer the
// machines; it never causes an upstream gateway read (the background poll in usagegateways.go owns those).
func (d *Devices) CapacitySnapshot(ctx context.Context) proto.CapacitySnapshot {
	now := time.Now()
	inventory := d.usageGW.gatewayAccounts()
	accounts := d.usageWin.poll(ctx, d.usageSources(), now)
	return buildCapacitySnapshot(inventory, accounts, now)
}
