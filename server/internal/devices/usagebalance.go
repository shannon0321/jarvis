package devices

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Prepaid balances as a source of the sidebar's usage strip (#11825, docs/server/usage-windows.md "Prepaid
// balances"). Some providers have no rate-limit window but do report how much money is left (the official DeepSeek
// launcher's GET /user/balance). The assistant reads it, since it owns the launchers and their sealed keys; this keeps
// the last good amount of each launcher, replaces it when a read works, and marks a failed read instead of turning the
// old amount into a zero or hiding it.
//
// The key never reaches here: LauncherBalances hands over an account with an amount or a problem code, no credential.

const (
	usageBalancePoll      = 5 * time.Minute  // how often the launchers are asked
	usageBalanceTick      = 15 * time.Second // how often the loop checks whether they are due
	usageBalanceFetchMost = 20 * time.Second // one whole read across all launchers
	usageQuotaFetchMost   = 45 * time.Second // one whole read across gateway quota launchers
	usageRefreshFloor     = 15 * time.Second // minimum gap between manual refresh nudges of background pollers
)

// balanceState is what is known of one launcher.
type balanceState struct {
	// account is the last sample: its Balance is nil before the first successful read, its Problem why the last attempt
	// failed ("" when it worked).
	account proto.UsageAccount
	// credential is the non-secret digest of the last resolved key (UsageAccount.BalanceCredential). A different one
	// means the launcher's key was replaced or rotated: the kept amount belongs to another account.
	credential string
	// sealedCredential is the non-secret digest of the launcher's sealed key material
	// (UsageAccount.BalanceSealedCredential). Kept separate from credential so a temporary open/resolution failure of
	// unchanged sealed material retains the last known amount marked stale, while a replaced seal clears it.
	sealedCredential string
}

// usageBalances polls the launchers' balances and holds their last samples.
type usageBalances struct {
	mu      sync.Mutex
	fetch   func(ctx context.Context) (accounts []proto.UsageAccount, known bool)
	state   map[string]*balanceState
	lastTry time.Time
	done    bool // true after the first pollDue finished
	wake    chan struct{}
	// changed is called when the samples changed (the sidebar's merged list is stale).
	changed func()
	logf    func(string, ...any)
}

func (b *usageBalances) init(fetch func(context.Context) ([]proto.UsageAccount, bool), changed func(), logf func(string, ...any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fetch, b.changed, b.logf = fetch, changed, logf
	if b.state == nil {
		b.state = map[string]*balanceState{}
	}
	if b.wake == nil {
		b.wake = make(chan struct{}, 1)
	}
}

func (b *usageBalances) warming() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fetch != nil && !b.done
}

func (b *usageBalances) nudge(now time.Time) {
	b.mu.Lock()
	if b.fetch == nil || (!b.lastTry.IsZero() && now.Sub(b.lastTry) < usageRefreshFloor) {
		b.mu.Unlock()
		return
	}
	b.lastTry = time.Time{}
	w := b.wake
	b.mu.Unlock()
	if w != nil {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// run asks the launchers that are due until ctx ends. One read covers every launcher: the assistant knows the list.
func (b *usageBalances) run(ctx context.Context) {
	b.mu.Lock()
	on := b.fetch != nil
	if b.wake == nil {
		b.wake = make(chan struct{}, 1)
	}
	wake := b.wake
	b.mu.Unlock()
	if !on {
		return
	}
	tick := time.NewTicker(usageBalanceTick)
	defer tick.Stop()
	for {
		b.pollDue(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		}
	}
}

// pollDue reads once when the interval has passed (and the first time). A launcher list that cannot be read keeps
// everything as it was and waits for the next interval.
func (b *usageBalances) pollDue(ctx context.Context, now time.Time) {
	b.mu.Lock()
	if b.fetch == nil {
		b.mu.Unlock()
		return
	}
	if !b.lastTry.IsZero() && now.Sub(b.lastTry) < usageBalancePoll {
		b.mu.Unlock()
		return
	}
	b.lastTry = now
	fetch := b.fetch
	b.mu.Unlock()

	c, cancel := context.WithTimeout(ctx, usageBalanceFetchMost)
	samples, known := fetch(c)
	cancel()

	b.mu.Lock()
	b.done = true
	if known {
		b.applyLocked(samples, now)
	}
	changed := b.changed
	b.mu.Unlock()
	if known && changed != nil {
		changed()
	}
}

// applyLocked takes one read's samples. A launcher that still exists keeps its last good amount while a read fails;
// one that is gone is forgotten. A read that failed before the first success keeps an account with no Balance, so the
// sidebar can say the balance is unavailable instead of showing nothing (which would read as zero).
func (b *usageBalances) applyLocked(samples []proto.UsageAccount, now time.Time) {
	seen := map[string]bool{}
	for _, a := range samples {
		if a.Ref == "" {
			continue
		}
		seen[a.Ref] = true
		st := b.state[a.Ref]
		if st == nil {
			if a.BalanceSkipped {
				// Never fabricate a row for a launcher that has not had a full attempt yet.
				continue
			}
			st = &balanceState{}
			b.state[a.Ref] = st
		}
		// A key the user replaced or rotated is another credential: the amount kept from the old one is not this
		// credential's last known balance, so a failed or skipped read after the change must not keep showing it.
		// Resolved-key and sealed-material identities are tracked separately:
		//   - when a key resolved, compare resolved-key digests (catches secret-reference rotation even when sealed
		//     bytes stay constant, and tolerates re-sealing the same key with a fresh nonce);
		//   - when no key resolved, compare sealed-material digests (retains the last amount across a temporary
		//     open/resolution failure of unchanged sealed material, while clearing it if the seal itself changed).
		changed := false
		switch {
		case a.BalanceCredential != "":
			if st.credential != "" && a.BalanceCredential != st.credential {
				changed = true
			}
		case a.BalanceSealedCredential != "":
			if st.sealedCredential != "" && a.BalanceSealedCredential != st.sealedCredential {
				changed = true
			}
		}
		if changed {
			st.account.Balance, st.account.SampledAt, st.account.Problem = nil, time.Time{}, ""
			st.credential = ""
		}
		if a.BalanceCredential != "" {
			st.credential = a.BalanceCredential
		}
		if a.BalanceSealedCredential != "" {
			st.sealedCredential = a.BalanceSealedCredential
		}
		if a.BalanceSkipped {
			// The poll's overall deadline ended before this launcher got a full attempt: keep whatever compatible
			// state it had without marking it unreachable or treating it as removed.
			continue
		}
		if a.Balance == nil {
			a.Problem = balanceProblem(a.Problem)
			if st.account.Balance != nil { // keep the last amount and when it was sampled; only the failure is news
				st.account.Name, st.account.Problem = a.Name, a.Problem
				continue
			}
		} else {
			a.Problem = ""
		}
		a.SampledAt = now.UTC()
		st.account = a
	}
	for ref := range b.state {
		if !seen[ref] {
			delete(b.state, ref)
		}
	}
}

// accounts are the launchers' samples as the sidebar's merge takes them. A failed last read says so (Problem); the merge
// decides what is stale, and nothing is replaced by a made-up number.
func (b *usageBalances) accounts(now time.Time) []proto.UsageAccount {
	b.mu.Lock()
	defer b.mu.Unlock()
	refs := make([]string, 0, len(b.state))
	for ref := range b.state {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	out := make([]proto.UsageAccount, 0, len(refs))
	for _, ref := range refs {
		if a := b.state[ref].account; now.Sub(a.SampledAt) <= usageHubMaxAge {
			out = append(out, a)
		}
	}
	return out
}

// balanceProblem is what the usage panel says about a failed balance read: the provider turned the key away, could not
// be reached, or answered with something else. The words for each code live in the web's catalog.
func balanceProblem(code string) string {
	switch code {
	case "rejected", "unreachable", "failed":
		return code
	}
	return "failed"
}

// LauncherQuotaGroup is one gateway launcher's poll outcome (one launcher may yield multiple accounts from a usage
// extension, or one account from a quota plugin). Skipped retains previously cached accounts unchanged when the poll
// deadline expired before this launcher finished; Problem retains all previously cached accounts marked stale.
type LauncherQuotaGroup struct {
	Key      string
	Accounts []proto.UsageAccount
	Problem  string
	Skipped  bool
}

// usageLauncherQuotas polls gateway launchers whose host matches an installed usage or quota extension so they appear
// automatically in GET /api/v1/usage/windows and the sidebar usage strip alongside local CLI accounts, balances, and
// explicitly configured gateways.
type usageLauncherQuotas struct {
	mu      sync.Mutex
	fetch   func(ctx context.Context, skipUsageExtensions map[string]bool) (groups []LauncherQuotaGroup, known bool)
	skip    func() map[string]bool
	enabled func() bool
	state   map[string][]proto.UsageAccount
	lastTry time.Time
	done    bool
	wake    chan struct{}
	changed func()
	logf    func(string, ...any)
}

func (q *usageLauncherQuotas) init(
	fetch func(ctx context.Context, skipUsageExtensions map[string]bool) ([]LauncherQuotaGroup, bool),
	skip func() map[string]bool,
	enabled func() bool,
	changed func(),
	logf func(string, ...any),
) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fetch, q.skip, q.enabled, q.changed, q.logf = fetch, skip, enabled, changed, logf
	if q.state == nil {
		q.state = map[string][]proto.UsageAccount{}
	}
	if q.wake == nil {
		q.wake = make(chan struct{}, 1)
	}
}

func (q *usageLauncherQuotas) warming() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fetch == nil || q.done {
		return false
	}
	return q.enabled == nil || q.enabled()
}

func (q *usageLauncherQuotas) nudge(now time.Time) {
	q.mu.Lock()
	if q.fetch == nil || (!q.lastTry.IsZero() && now.Sub(q.lastTry) < usageRefreshFloor) {
		q.mu.Unlock()
		return
	}
	q.lastTry = time.Time{}
	w := q.wake
	q.mu.Unlock()
	if w != nil {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// configChanged reacts immediately to manager.json usage config edits (e.g. disabling gateways globally or taking over
// a launcher as an explicit extension source) so no stale ext-auto rows linger for 5 minutes.
func (q *usageLauncherQuotas) configChanged() {
	q.mu.Lock()
	if q.fetch == nil {
		q.mu.Unlock()
		return
	}
	off := q.enabled != nil && !q.enabled()
	if off {
		clear(q.state)
	}
	q.lastTry = time.Time{}
	w, changed := q.wake, q.changed
	q.mu.Unlock()
	if w != nil && !off {
		select {
		case w <- struct{}{}:
		default:
		}
	}
	if changed != nil {
		changed()
	}
}

func (q *usageLauncherQuotas) run(ctx context.Context) {
	q.mu.Lock()
	on := q.fetch != nil
	if q.wake == nil {
		q.wake = make(chan struct{}, 1)
	}
	wake := q.wake
	q.mu.Unlock()
	if !on {
		return
	}
	tick := time.NewTicker(usageBalanceTick)
	defer tick.Stop()
	for {
		q.pollDue(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		}
	}
}

func (q *usageLauncherQuotas) pollDue(ctx context.Context, now time.Time) {
	q.mu.Lock()
	if q.fetch == nil {
		q.mu.Unlock()
		return
	}
	if q.enabled != nil && !q.enabled() {
		had := len(q.state) > 0
		clear(q.state)
		changed := q.changed
		q.mu.Unlock()
		if had && changed != nil {
			changed()
		}
		return
	}
	if !q.lastTry.IsZero() && now.Sub(q.lastTry) < usageBalancePoll {
		q.mu.Unlock()
		return
	}
	q.lastTry = now
	fetch, skipFn := q.fetch, q.skip
	q.mu.Unlock()

	var skip map[string]bool
	if skipFn != nil {
		skip = skipFn()
	}
	c, cancel := context.WithTimeout(ctx, usageQuotaFetchMost)
	groups, known := fetch(c, skip)
	cancel()

	q.mu.Lock()
	if known {
		q.done = true
		q.applyLocked(groups, now)
	} else {
		// Extensions or launcher store were not ready yet: keep warming=true and retry on the next tick instead of
		// waiting 5 minutes.
		q.lastTry = time.Time{}
	}
	changed := q.changed
	q.mu.Unlock()
	if known && changed != nil {
		changed()
	}
}

func (q *usageLauncherQuotas) applyLocked(groups []LauncherQuotaGroup, now time.Time) {
	seen := map[string]bool{}
	for _, g := range groups {
		if g.Key == "" {
			continue
		}
		seen[g.Key] = true
		if g.Skipped {
			// Overall poll deadline ended before this launcher finished: retain any cached accounts untouched.
			continue
		}
		if g.Problem != "" {
			prev := q.state[g.Key]
			prob := balanceProblem(g.Problem)
			if len(prev) > 0 {
				kept := make([]proto.UsageAccount, len(prev))
				for i, a := range prev {
					a.Problem = prob
					a.Stale = true
					kept[i] = a
				}
				q.state[g.Key] = kept
			} else if len(g.Accounts) > 0 {
				// First read failed on an auto-wired gateway launcher: keep its failure row so the sidebar/popover
				// shows the real failure state instead of misreporting "No quota data connected".
				failed := make([]proto.UsageAccount, len(g.Accounts))
				for i, a := range g.Accounts {
					if a.SampledAt.IsZero() {
						a.SampledAt = now.UTC()
					}
					a.Problem = prob
					a.Stale = true
					failed[i] = a
				}
				q.state[g.Key] = failed
			} else {
				delete(q.state, g.Key)
			}
			continue
		}
		if len(g.Accounts) == 0 {
			delete(q.state, g.Key)
			continue
		}
		fresh := make([]proto.UsageAccount, len(g.Accounts))
		for i, a := range g.Accounts {
			if a.SampledAt.IsZero() {
				a.SampledAt = now.UTC()
			}
			fresh[i] = a
		}
		q.state[g.Key] = fresh
	}
	for key := range q.state {
		if !seen[key] {
			delete(q.state, key)
		}
	}
}

func (q *usageLauncherQuotas) accounts(now time.Time) []proto.UsageAccount {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.enabled != nil && !q.enabled() {
		return nil
	}
	keys := make([]string, 0, len(q.state))
	for k := range q.state {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]proto.UsageAccount, 0, len(keys))
	for _, k := range keys {
		for _, a := range q.state[k] {
			if now.Sub(a.SampledAt) <= usageHubMaxAge {
				out = append(out, a)
			}
		}
	}
	return out
}
