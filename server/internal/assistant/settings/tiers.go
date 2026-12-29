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
	"github.com/shannon0321/jarvis/server/internal/prompts"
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
}

// persona_settings model_profiles.tiers: the tiers of the model
// profiles, read and edited in a conversation, so they can be set up from every app without an editor of their own.
// A set changes the selected tiers in every profile unless it names some. What it would change is checked
// first (a launcher no computer has never reaches the card), shown on the approval card, and saved at the revision the
// card was made from: profiles edited in the meantime are a conflict, never overwritten.

// TierEdit is model_profiles.tiers' set value. A field left out keeps the tier's own; a different launcher drops the
// old model and effort (they were the old launcher's), as a provider change does in Model Settings.
type TierEdit struct {
	ContextPolicy  *proto.ContextPolicy `json:"context_policy"`
	Tier           string               `json:"tier"`
	Tiers          []string             `json:"tiers"`
	All            bool                 `json:"all"`
	Except         []string             `json:"except"`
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

// tierChange identifies one changed tier in one profile.
type tierChange struct {
	ID, Name, Tier string
	Before, After  *assistantwire.ModelTier
}

func (e TierEdit) names(tiers map[string]assistantwire.ModelTier) []string {
	if e.All {
		names := slices.Sorted(maps.Keys(tiers))
		return slices.DeleteFunc(names, func(name string) bool { return slices.Contains(e.Except, name) })
	}
	if e.Tier != "" {
		return []string{e.Tier}
	}
	return e.Tiers
}

func (e TierEdit) patch(t assistantwire.ModelTier) assistantwire.ModelTier {
	if e.Launcher != nil && strings.TrimSpace(*e.Launcher) != t.Launcher {
		t = assistantwire.ModelTier{Launcher: strings.TrimSpace(*e.Launcher), Description: t.Description, Title: t.Title}
	}
	if e.Model != nil && strings.TrimSpace(*e.Model) != t.Model {
		t.Speed = ""
	}
	for _, f := range []struct {
		set  *string
		into *string
	}{{e.Model, &t.Model}, {e.Effort, &t.Effort}, {e.Speed, &t.Speed}, {e.PermissionMode, &t.PermissionMode}, {e.Description, &t.Description}, {e.Title, &t.Title}} {
		if f.set != nil {
			*f.into = strings.TrimSpace(*f.set)
		}
	}
	if e.ContextPolicy != nil {
		t.ContextPolicy = e.ContextPolicy
		if contextpolicy.Empty(t.ContextPolicy) {
			t.ContextPolicy = nil
		}
	}
	return t
}

// editTiers works on a private snapshot. Only changed tiers need a current model ID.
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
		p := &profiles[i]
		tiers := maps.Clone(p.Tiers)
		start := len(changes)
		for _, name := range e.names(tiers) {
			was, had := tiers[name]
			c := tierChange{ID: p.ID, Name: p.Name, Tier: name}
			if had {
				c.Before = &was
			}
			if e.Remove {
				if !had {
					continue
				}
				delete(tiers, name)
			} else {
				t := e.patch(was)
				if had && equalTier(t, was) {
					continue
				}
				if !had && t.Launcher == "" {
					return nil, fmt.Errorf("%s (%s) has no tier %s yet: give its launcher to add it there, or name other profiles", p.Name, p.ID, name)
				}
				if err := CheckTierModel(name, t); err != nil {
					return nil, fmt.Errorf("%s (%s): %w", p.Name, p.ID, err)
				}
				if tiers == nil {
					tiers = map[string]assistantwire.ModelTier{}
				}
				tiers[name], c.After = t, &t
			}
			changes = append(changes, c)
		}
		if len(changes) == start {
			continue
		}
		if err := CheckTiers(tiers); err != nil {
			return nil, fmt.Errorf("%s (%s): %w", p.Name, p.ID, err)
		}
		if len(tiers) == 0 {
			tiers = nil
		}
		p.Tiers, p.UpdatedAt = tiers, now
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
		return x.ID == y.ID && x.Tier == y.Tier && same(x.Before, y.Before) && same(x.After, y.After)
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
		return e, fmt.Errorf("value must be an object: %s (%v)", prompts.ModelTiersValue(), err)
	}
	e.Tier = strings.TrimSpace(e.Tier)
	names := e.Tiers
	switch {
	case e.All && e.Tier == "" && e.Tiers == nil:
		names = e.Except
	case e.All || e.Except != nil:
		return e, errors.New("use all: true with optional except and no tier or tiers")
	case e.Tier != "" && e.Tiers == nil:
		names = []string{e.Tier}
	case e.Tier != "" || len(e.Tiers) == 0:
		return e, errors.New("give tier, a non-empty tiers list, or all: true")
	}
	for i, name := range names {
		name = strings.TrimSpace(name)
		if !modelTierName.MatchString(name) {
			return e, i18n.Err("assistant-model_profiles.err_tier_name", i18n.Args{"tier": name})
		}
		names[i] = name
	}
	policy, err := contextpolicy.Decode(input.ContextPolicy)
	if err != nil {
		return e, err
	}
	e.ContextPolicy = policy
	given := e.ContextPolicy != nil || e.Launcher != nil || e.Model != nil || e.Effort != nil || e.Speed != nil || e.PermissionMode != nil || e.Description != nil || e.Title != nil
	switch {
	case e.Remove && (e.Tier == "" || given || e.ApplyToIdleSessions):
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
			return fmt.Errorf("%s (%s): %w", c.Name, c.ID, ProfileEffortError(c.Tier, c.After.Effort, proto.EffortLevels))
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
	if p.edit.Tier == "" {
		byProfile := make(map[string][]string)
		for _, c := range p.changes {
			byProfile[c.ID] = append(byProfile[c.ID], c.Tier)
		}
		var lines []string
		for _, id := range slices.Sorted(maps.Keys(byProfile)) {
			lines = append(lines, id+" · "+strings.Join(byProfile[id], ", "))
		}
		return strings.Join(lines, "\n")
	}
	lines := make([]string, 0, len(p.changes))
	for _, c := range p.changes {
		lines = append(lines, i18n.T(l, "assistant-settings_tool.change_model_tier", i18n.Args{"profile": c.Name, "tier": c.Tier,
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
		fields = append(fields, c.ID+".tiers."+c.Tier)
	}
	return fields, nil
}

// Updates returns only the tiers changed in the profile in use at commit time.
func (p TierProposal) Updates(active string) map[string]assistantwire.ModelTier {
	out := make(map[string]assistantwire.ModelTier)
	for _, c := range p.changes {
		if c.ID == active && c.After != nil {
			out[c.Tier] = *c.After
		}
	}
	return out
}

func (p TierProposal) Result(profiles []TierProfile, active string) string {
	changes, e := p.changes, p.edit
	if e.Tier == "" {
		return fmt.Sprintf("Saved %d tier changes.", len(changes))
	}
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
		if p.ID == active {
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
