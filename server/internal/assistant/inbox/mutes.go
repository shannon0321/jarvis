package inbox

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// inboxMutesKey is where the mutes are kept.
const inboxMutesKey = "inbox_mutes"

// MuteOption is one thing an item can be muted by: a tag (connector.TagRepo, TagChat, TagSender) and its value,
// with a name for people.
type MuteOption struct {
	Tag   string `json:"tag"`
	Value string `json:"value"`
	Name  string `json:"name"`
}

// InboxMute is a mute the user set: nothing of Source tagged Tag = Value stays in the
type InboxMute struct {
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	SourceName string    `json:"source_name,omitempty"` // listed only
	Tag        string    `json:"tag"`
	Value      string    `json:"value"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"created_at"`
}

var mutableTags = []string{connector.TagRepo, connector.TagChat, connector.TagSender}

// mutesOf is what it can be muted by.
func mutesOf(it *InboxItem) []MuteOption {
	var out []MuteOption
	add := func(tag, value, name string) {
		if value == "" || slices.ContainsFunc(out, func(m MuteOption) bool { return m.Tag == tag }) {
			return
		}
		if name == "" {
			name = value
		}
		out = append(out, MuteOption{Tag: tag, Value: value, Name: name})
	}
	switch {
	case it.Connector != nil:
		for _, t := range it.Connector.Tags {
			if slices.Contains(mutableTags, t.Key) {
				add(t.Key, t.Value, t.Name)
			}
		}
	case it.Lark != nil && it.Doc == nil && it.Moment == nil:
		add(connector.TagChat, it.Lark.FeedID, cmp.Or(it.Where, it.Title))
		if it.Lark.IsGroup {
			add(connector.TagSender, it.Lark.SenderID, it.Sender)
		}
	case it.Mail != nil:
		add(connector.TagSender, strings.ToLower(it.Mail.From.Email), it.Mail.From.Name)
	}
	return out
}

// mutedBy is the mute that covers it, nil when none does.
func mutedBy(mutes []InboxMute, it *InboxItem) *InboxMute {
	for _, o := range mutesOf(it) {
		for i := range mutes {
			if m := &mutes[i]; m.Source == it.Source && m.Tag == o.Tag && m.Value == o.Value {
				return m
			}
		}
	}
	return nil
}

// applyMutes files the open items the mutes cover as done (read), saying which mute; under b.mu. The writes are
// settled (rollback.go): a filing whose row fails reopens the item, and the next round files it again.
func (b *inboxBook) applyMutes(now time.Time) []*inboxWrite {
	if len(b.mutes) == 0 {
		return nil
	}
	var changed []*inboxWrite
	for _, it := range b.items {
		if !it.open() {
			continue
		}
		if m := mutedBy(b.mutes, it); m != nil {
			w := beginWrite(it)
			b.fileMuted(it, now, m.Name)
			b.settle(w)
			changed = append(changed, w)
		}
	}
	return changed
}

// fileMuted keeps done_by=read for compatibility, but records the mute as the cause. Under b.mu.
func (b *inboxBook) fileMuted(it *InboxItem, at time.Time, name string) {
	it.done(at, "read")
	b.chainAdd(it, InboxChainEntry{Kind: ChainDone, At: at.UTC(), Text: i18n.T(b.userLang(), "assistant-inbox_chain.done_muted"), By: DoneByMuted})
	it.Reason = b.mutedReason(name)
}

func itemsOf(ws []*inboxWrite) []*InboxItem {
	out := make([]*InboxItem, len(ws))
	for i, w := range ws {
		out[i] = w.it
	}
	return out
}

// loadInboxMutes reads the mutes kept, joining any added before; false when the database could not be read.
func (d *Domain) loadInboxMutes(ctx context.Context) bool {
	st := d.deps.Settings()
	if st == nil {
		return true
	}
	b := &d.inboxBook
	b.mutesMu.Lock()
	defer b.mutesMu.Unlock()
	var kept []InboxMute
	if _, err := st.Setting(ctx, inboxMutesKey, &kept); err != nil {
		d.deps.Logf("inbox: mutes: %v", err)
		return false
	}
	b.mu.Lock()
	for _, m := range b.mutes {
		if !slices.ContainsFunc(kept, func(k InboxMute) bool { return k.Source == m.Source && k.Tag == m.Tag && k.Value == m.Value }) {
			kept = append(kept, m)
		}
	}
	b.mutes = kept
	b.mu.Unlock()
	return true
}

// putMutes keeps the given mutes snapshot; the caller holds mutesMu. A nil store means mutes are memory-only.
func (d *Domain) putMutes(ctx context.Context, mutes []InboxMute) error {
	st := d.deps.Settings()
	if st == nil {
		return nil
	}
	return st.PutSetting(ctx, inboxMutesKey, mutes)
}

// AddMute adds a mute (the same one twice is one) and files what it covers; it returns the mute and how many
// items it filed.
func (d *Domain) addMute(ctx context.Context, m InboxMute) (InboxMute, int, error) {
	b := &d.inboxBook
	b.mutesMu.Lock()
	defer b.mutesMu.Unlock()
	b.mu.Lock()
	i := slices.IndexFunc(b.mutes, func(x InboxMute) bool { return x.Source == m.Source && x.Tag == m.Tag && x.Value == m.Value })
	if i >= 0 {
		m = b.mutes[i]
	} else {
		if m.ID == "" {
			m.ID = fmt.Sprintf("m%d", d.deps.Clock.Now().UnixNano())
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = d.deps.Clock.Now().UTC()
		}
	}
	// Persist a new mute before it enters memory: a failed save leaves the mute and the items it would file
	// untouched, so the failure shows to the user and a retry is idempotent (a mute already here files as before).
	if i < 0 {
		next := append(slices.Clone(b.mutes), m)
		b.mu.Unlock()
		if err := d.putMutes(ctx, next); err != nil {
			return m, 0, err
		}
		b.mu.Lock()
		b.mutes = append(b.mutes, m)
	}
	changed := b.applyMutes(d.deps.Clock.Now())
	b.mu.Unlock()
	// The mute stays kept; only the items whose rows failed reopen, so the answer is an error and a retry (the same
	// mute, idempotent) files them again.
	if failed := d.saveWrites(ctx, changed, "its filing by a mute"); len(failed) > 0 {
		return m, 0, ErrNotPersisted
	}
	return m, len(changed), nil
}

// removeMutes takes the mutes drop says yes to away; what they covered stays done. The mutes stay live until the
// removal is persisted (a failed removal changes nothing); unmuting never reopens what a mute filed anyway.
func (d *Domain) removeMutes(ctx context.Context, drop func(InboxMute) bool) error {
	b := &d.inboxBook
	b.mutesMu.Lock()
	defer b.mutesMu.Unlock()
	b.mu.Lock()
	next := slices.DeleteFunc(slices.Clone(b.mutes), drop)
	removed := len(next) != len(b.mutes)
	b.mu.Unlock()
	// Persist the smaller set first: on failure the mutes in memory stay, so a retry removes them cleanly.
	if !removed {
		return nil
	}
	if err := d.putMutes(ctx, next); err != nil {
		return err
	}
	b.mu.Lock()
	b.mutes = next
	b.mu.Unlock()
	return nil
}

// repoMute is the mute of a source's repository.
func repoMute(source, repo string) InboxMute {
	return InboxMute{Source: source, Tag: connector.TagRepo, Value: strings.ToLower(repo), Name: repo}
}

// InboxRepoMutes is repo_mutes: the source's muted repositories, after making p.Repos its repository mutes (the
// others unmuted) or adding them (p.Add) when p.Set.
func (d *Domain) InboxRepoMutes(ctx context.Context, p assistantwire.InboxRepoMutes) ([]string, error) {
	if err := d.Ready(ctx); err != nil { // the mutes kept are not known: neither listed nor set
		return nil, err
	}
	if p.Set {
		keep := map[string]bool{}
		for _, r := range p.Repos {
			if !strings.Contains(r, "/") {
				return nil, i18n.ErrEnglish("inbox-errors.muted_repository", i18n.Args{"repo": strconv.Quote(r)})
			}
			keep[strings.ToLower(r)] = true
		}
		if !p.Add {
			if err := d.removeMutes(ctx, func(m InboxMute) bool { return m.Source == p.Source && m.Tag == connector.TagRepo && !keep[m.Value] }); err != nil {
				return nil, err
			}
		}
		for _, r := range p.Repos {
			if _, _, err := d.addMute(ctx, repoMute(p.Source, r)); err != nil {
				return nil, err
			}
		}
	}
	repos := []string{}
	for _, m := range d.listedMutes() {
		if m.Source == p.Source && m.Tag == connector.TagRepo {
			repos = append(repos, m.Name)
		}
	}
	return repos, nil
}

// ListedMutes are the mutes with their source's name.
func (d *Domain) listedMutes() []InboxMute {
	b := &d.inboxBook
	b.mu.Lock()
	mutes := slices.Clone(b.mutes)
	b.mu.Unlock()
	for i := range mutes {
		mutes[i].SourceName = b.sourceName(mutes[i].Source)
	}
	return mutes
}
