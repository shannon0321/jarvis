package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	maxModelTiers     = 12
	modelTierAbout    = 100
	modelTierTitle    = 24
	modelProfileValue = 200
)

var modelTierName = lazyre.New(`^[a-z][a-z0-9_-]{0,23}$`)

type TierProfile struct {
	ID, Name  string
	Tiers     map[string]assistantwire.ModelTier
	UpdatedAt time.Time
	Active    bool
}

// persona_settings model_profiles.tiers: the tiers of the model
// profiles, read and edited in a conversation, so they can be set up from every app without an editor of their own.
// A set changes one tier in every profile unless it names some, so a switch keeps it. What it would change is checked
// first (a launcher no computer has never reaches the card), shown on the approval card, and saved at the revision the
// card was made from: profiles edited in the meantime are a conflict, never overwritten.

// TierEdit is model_profiles.tiers' set value. A field left out keeps the tier's own; a different launcher drops the
// old model and effort (they were the old launcher's), as a provider change does in Model Settings.
type TierEdit struct {
	ContextPolicy  *proto.ContextPolicy `json:"context_policy"`
	Tier           string               `json:"tier"`
	Launcher       *string              `json:"launcher"`
	Model          *string              `json:"model"`
	Effort         *string              `json:"effort"`
	Speed          *string              `json:"speed"`
	PermissionMode *string              `json:"permission_mode"`
	Description    *string              `json:"description"`
	Title          *string              `json:"title"`
	Profiles       []string             `json:"profiles"`
	Remove         bool                 `json:"remove"`
	// ApplyToIdleSessions also moves the idle sessions of open tasks bound to the tier onto its new model (tiersync).
	ApplyToIdleSessions bool `json:"apply_to_idle_sessions"`
}

// tierChange is what a set does to one profile: the tier before and after (nil: none).
type tierChange struct {
	ID, Name      string
	Before, After *assistantwire.ModelTier
}

// editTiers applies e to ps (fresh from the store; changed in place) and says what changed in which profile. Only the
// tiers are checked: something else in a profile that no longer holds (a deleted provider) does not stop a tier edit.
func editTiers(profiles []TierProfile, e TierEdit, now time.Time) ([]tierChange, error) {
	targets := e.Profiles
	if len(targets) == 0 {
		for _, p := range profiles {
			targets = append(targets, p.ID)
		}
	}
	var changes []tierChange
	for _, id := range targets {
		i := slices.IndexFunc(profiles, func(p TierProfile) bool { return p.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("no model profile %q (profiles: %s)", id, profileIDs(profiles))
		}
		p := profiles[i]
		p.Tiers = maps.Clone(p.Tiers)
		was, had := p.Tiers[e.Tier]
		if e.Remove {
			if !had {
				continue
			}
			delete(p.Tiers, e.Tier)
		} else {
			t := was
			if e.Launcher != nil && strings.TrimSpace(*e.Launcher) != t.Launcher {
				t = assistantwire.ModelTier{Launcher: strings.TrimSpace(*e.Launcher), Description: t.Description, Title: t.Title}
			}
			for _, f := range []struct {
				set  *string
				into *string
			}{{e.Model, &t.Model}, {e.Effort, &t.Effort}, {e.Speed, &t.Speed}, {e.PermissionMode, &t.PermissionMode}, {e.Description, &t.Description}, {e.Title, &t.Title}} {
				if f.set != nil {
					*f.into = strings.TrimSpace(*f.set)
				}
			}
			if !had && t.Launcher == "" {
				return nil, fmt.Errorf("%s (%s) has no tier %s yet: give its launcher to add it there, or name other profiles", p.Name, p.ID, e.Tier)
			}
			if e.ContextPolicy != nil {
				t.ContextPolicy = e.ContextPolicy
				if contextpolicy.Empty(t.ContextPolicy) {
					t.ContextPolicy = nil
				}
			}
			if had && equalTier(t, was) {
				continue
			}
			if p.Tiers == nil {
				p.Tiers = map[string]assistantwire.ModelTier{}
			}
			p.Tiers[e.Tier] = t
		}
		if err := CheckTiers(p.Tiers); err != nil {
			return nil, fmt.Errorf("%s (%s): %w", p.Name, p.ID, err)
		}
		if t, ok := p.Tiers[e.Tier]; ok {
			if err := CheckTierModel(e.Tier, t); err != nil { // only the tier edited: another's old model blocks nothing
				return nil, fmt.Errorf("%s (%s): %w", p.Name, p.ID, err)
			}
		}
		if len(p.Tiers) == 0 {
			p.Tiers = nil
		}
		c := tierChange{ID: p.ID, Name: p.Name}
		if had {
			c.Before = &was
		}
		if t, ok := p.Tiers[e.Tier]; ok {
			c.After = &t
		}
		p.UpdatedAt = now
		profiles[i] = p
		changes = append(changes, c)
	}
	if e.Remove && len(changes) == 0 {
		return nil, fmt.Errorf("no profile named has a tier %s", e.Tier)
	}
	return changes, nil
}

// sameTierChanges: whether two sets of changes are the same, profile by profile.
func sameTierChanges(a, b []tierChange) bool {
	same := func(x, y *assistantwire.ModelTier) bool {
		return (x == nil) == (y == nil) && (x == nil || equalTier(*x, *y))
	}
	return slices.EqualFunc(a, b, func(x, y tierChange) bool {
		return x.ID == y.ID && same(x.Before, y.Before) && same(x.After, y.After)
	})
}

func equalTier(a, b assistantwire.ModelTier) bool {
	policiesEqual := a.ContextPolicy.Equal(b.ContextPolicy)
	a.ContextPolicy, b.ContextPolicy = nil, nil
	return policiesEqual && a == b
}

func profileIDs(ps []TierProfile) string {
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	return strings.Join(ids, ", ")
}

func ParseTierEdit(v json.RawMessage) (TierEdit, error) {
	var e TierEdit
	type editFields TierEdit
	input := struct {
		*editFields
		ContextPolicy json.RawMessage `json:"context_policy"`
	}{editFields: (*editFields)(&e)}
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return e, fmt.Errorf("value must be an object: %s (%v)", ModelTiersValue, err)
	}
	e.Tier = strings.TrimSpace(e.Tier)
	if !modelTierName.MatchString(e.Tier) {
		return e, i18n.Err("assistant-model_profiles.err_tier_name", i18n.Args{"tier": e.Tier})
	}
	policy, err := contextpolicy.Decode(input.ContextPolicy)
	if err != nil {
		return e, err
	}
	e.ContextPolicy = policy
	given := e.ContextPolicy != nil || e.Launcher != nil || e.Model != nil || e.Effort != nil || e.Speed != nil || e.PermissionMode != nil || e.Description != nil || e.Title != nil
	switch {
	case e.Remove && (given || e.ApplyToIdleSessions):
		return e, errors.New("remove takes only tier and profiles")
	case !e.Remove && !given:
		return e, errors.New("give what to set (launcher, model, effort, speed, permission_mode, description, title, context_policy), or remove: true")
	}
	return e, nil
}

type TierProposal struct {
	edit     TierEdit
	revision int64
	changes  []tierChange
}

func (d *Domain[P]) ProposeTierEdit(profiles []TierProfile, revision int64, edit TierEdit) (TierProposal, error) {
	changes, err := editTiers(profiles, edit, d.deps.Now().UTC())
	return TierProposal{edit, revision, changes}, err
}

func (p TierProposal) Unchanged() bool { return len(p.changes) == 0 }

// CheckLaunchers holds the edited tiers to what their launchers take: a thinking level, a permission mode.
func (p TierProposal) CheckLaunchers(takesEffort func(launcher, effort string) bool, modes func(launcher string) []string) error {
	for _, c := range p.changes {
		switch {
		case c.After == nil:
		case !takesEffort(c.After.Launcher, c.After.Effort):
			return fmt.Errorf("%s (%s): %w", c.Name, c.ID, ProfileEffortError(p.edit.Tier, c.After.Effort, proto.EffortLevels))
		case c.After.PermissionMode != "" && !slices.Contains(modes(c.After.Launcher), c.After.PermissionMode):
			return fmt.Errorf("%s (%s): %w", c.Name, c.ID, i18n.Err("assistant-models.err_permission_mode_unsupported"))
		}
	}
	return nil
}

func (p TierProposal) CheckContext(check func(assistantwire.ModelTier) error) error {
	for _, c := range p.changes {
		if c.After != nil && !contextpolicy.Empty(c.After.ContextPolicy) {
			if err := check(*c.After); err != nil {
				return fmt.Errorf("%s (%s): %w", c.Name, c.ID, err)
			}
		}
	}
	return nil
}

func (p TierProposal) Card(l i18n.Lang) string {
	lines := make([]string, 0, len(p.changes))
	for _, c := range p.changes {
		lines = append(lines, i18n.T(l, "assistant-settings_tool.change_model_tier", i18n.Args{"profile": c.Name, "tier": p.edit.Tier,
			"before": tierCardText(l, c.Before), "after": tierCardText(l, c.After)}))
	}
	return strings.Join(lines, "\n")
}

func (p TierProposal) Apply(profiles []TierProfile, revision int64, now time.Time) ([]string, error) {
	stale := fmt.Errorf("the model profiles changed after the card was shown, so nothing was saved: set it again for a new card (%w)", approvalops.ErrStale)
	if revision != p.revision {
		return nil, stale
	}
	changes, err := editTiers(profiles, p.edit, now)
	if err != nil {
		return nil, err
	}
	if !sameTierChanges(changes, p.changes) {
		return nil, stale
	}
	fields := make([]string, 0, len(changes))
	for _, c := range changes {
		fields = append(fields, c.ID+".tiers."+p.edit.Tier)
	}
	return fields, nil
}

func (p TierProposal) Result(profiles []TierProfile, active string) string {
	changes, e := p.changes, p.edit
	var done, without []string
	for _, c := range changes {
		done = append(done, c.ID)
	}
	for _, p := range profiles {
		if _, ok := p.Tiers[e.Tier]; !ok {
			without = append(without, p.ID)
		}
	}
	verb := "Saved tier "
	if e.Remove {
		verb = "Removed tier "
	}
	text := verb + e.Tier + " in " + strings.Join(done, ", ") + "."
	if len(without) > 0 && !e.Remove {
		text += " Profiles without it (a start on it fails while one of them is in use): " + strings.Join(without, ", ") + "."
	}
	if active == "" {
		text += " No profile is in use: tiers start nothing."
	}
	return text
}

// tierCardText is a tier as the approval card shows it in l.
func tierCardText(l i18n.Lang, t *assistantwire.ModelTier) string {
	if t == nil {
		return i18n.T(l, "assistant-settings_tool.none")
	}
	text := t.Summary()
	if t.Title != "" {
		text = t.Title + ": " + text
	}
	if t.Description != "" {
		text += " — " + t.Description
	}
	return Clipped(l, text)
}

func FormatTiers(profiles []TierProfile, active string) string {
	var b strings.Builder
	for _, p := range profiles {
		b.WriteString("- " + p.Name + " (" + p.ID + ")")
		if p.Active {
			b.WriteString(", in use")
		}
		b.WriteByte(':')
		if len(p.Tiers) == 0 {
			b.WriteString(" no tiers")
		}
		for _, name := range slices.Sorted(maps.Keys(p.Tiers)) {
			t := p.Tiers[name]
			b.WriteString("\n  - " + name)
			if t.Title != "" {
				b.WriteString(" (" + t.Title + ")")
			}
			b.WriteString(" = " + t.Summary())
			if t.Description != "" {
				b.WriteString(" — " + t.Description)
			}
		}
		b.WriteByte('\n')
	}
	if active == "" {
		b.WriteString("No profile is in use: tiers start nothing.\n")
	}
	b.WriteString("Effort levels: " + strings.Join(proto.EffortLevels, ", ") + ", and any other a model of the launcher lists (Codex: minimal, ultra).")
	return b.String()
}

// ModelTiersValue is the shape of model_profiles.tiers' set value, as the setting's list entry says it.
const ModelTiersValue = `{"tier": a name (lowercase letters, digits, _ -), "launcher": a launcher name, "model": a model id ("" the launcher's default), ` +
	`"effort": a level ("" the launcher's), "speed": standard | fast | ultrafast ("" the launcher's), ` +
	`"context_policy": {context_window_tokens?, auto_compact_tokens?} (positive token counts, replaces this tier's overrides, {} restores inheritance), ` +
	`"permission_mode": default | acceptEdits | plan | auto | bypassPermissions ("" the launcher's), "description": when to use it (one line, at most 100 characters), ` +
	`"title": the kind of work as the user calls it, in their language, which Settings shows in place of the name (at most 24 characters), ` +
	`"profiles": [profile ids] (default: every profile), "remove": true to delete it, "apply_to_idle_sessions": true to also move ` +
	`the idle sessions of open tasks on the tier to its new model}; a field left out keeps the tier's own ` +
	`(a different launcher drops model, effort, speed, permission_mode and context_policy), a new tier needs its launcher`

// CheckTiers is what saving tiers needs (normalized in place): names, a launcher each, model ids, effort levels
// and one-line descriptions. Whether a launcher exists is the editor's to check (settings_tiers.go): a ~/.zshrc one
// is known only to its computers.
func CheckTiers(tiers map[string]assistantwire.ModelTier) error {
	if len(tiers) > maxModelTiers {
		return i18n.Err("assistant-model_profiles.err_tiers", i18n.Args{"max": maxModelTiers})
	}
	for name, t := range tiers {
		if err := contextpolicy.ValidateValues(t.ContextPolicy); err != nil {
			return err
		}
		if proto.IsExternalLauncher(t.Launcher) {
			return i18n.Err("external-adapter.purpose_unsupported")
		}
		if !modelTierName.MatchString(name) {
			return i18n.Err("assistant-model_profiles.err_tier_name", i18n.Args{"tier": name})
		}
		if t.Launcher == "" {
			return i18n.Err("assistant-model_profiles.err_tier_launcher", i18n.Args{"tier": name})
		}
		for field, v := range map[string]string{"launcher": t.Launcher, "model": t.Model} {
			if !ValidProfileValue(v) || strings.Contains(v, " ") {
				return i18n.Err("assistant-model_profiles.err_value", i18n.Args{"where": name, "field": field})
			}
		}
		if !modelcatalog.LevelWord(t.Effort) {
			return ProfileEffortError(name, t.Effort, proto.EffortLevels)
		}
		if !proto.ValidSpeed(t.Speed) {
			return i18n.Err("assistant-model_profiles.err_tier_speed", i18n.Args{"tier": name, "speed": t.Speed})
		}
		if t.PermissionMode != "" && !slices.Contains(proto.PermissionModes, t.PermissionMode) {
			return ProfilePermissionModeError(name, t.PermissionMode)
		}
		if t.Description = strings.TrimSpace(t.Description); utf8.RuneCountInString(t.Description) > modelTierAbout ||
			strings.ContainsAny(t.Description, "\r\n\x00") {
			return i18n.Err("assistant-model_profiles.err_tier_description", i18n.Args{"tier": name, "max": modelTierAbout})
		}
		if t.Title = strings.TrimSpace(t.Title); utf8.RuneCountInString(t.Title) > modelTierTitle || strings.ContainsAny(t.Title, "\r\n\x00") {
			return i18n.Err("assistant-model_profiles.err_tier_title", i18n.Args{"tier": name, "max": modelTierTitle})
		}
		tiers[name] = t
	}
	return nil
}

// CheckTierModel is what a tier added or changed needs of its model: it goes to the agent as --model, so one that is no
// model id would fail every start on the tier (#1644). Tiers saved before this was checked are left as they are: a
// switch or an edit of something else never stops on them (a start on one says why).
func CheckTierModel(name string, t assistantwire.ModelTier) error {
	if t.Model != "" && !proto.ValidModelID(t.Model) {
		return i18n.Err("assistant-model_profiles.err_tier_model", i18n.Args{"tier": name, "model": t.Model})
	}
	return nil
}

func ProfileEffortError(where, effort string, levels []string) error {
	return i18n.Err("assistant-model_profiles.err_effort", i18n.Args{"where": where, "effort": effort, "levels": strings.Join(levels, " / ")})
}

func ProfilePermissionModeError(where, mode string) error {
	return i18n.Err("assistant-model_profiles.err_permission_mode", i18n.Args{"where": where, "mode": mode, "modes": strings.Join(proto.PermissionModes, " / ")})
}

func ValidProfileValue(v string) bool {
	return v == strings.TrimSpace(v) && !strings.ContainsAny(v, "\r\n\t\x00") && len(v) <= modelProfileValue
}
