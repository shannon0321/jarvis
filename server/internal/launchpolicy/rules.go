package launchpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Declarative launch rules: what a manager applies to the task Agents it dispatches, kept as one owner setting. A
// temporary default names the tier or model a start runs on when its caller named none, until it expires; a
// computer's scope limits the directories and the kinds of work it takes. A nil or empty Rules changes nothing, and
// every check reads the time it is given. A scope is a guard rail for the owner's own dispatches, not a sandbox: it
// reads the directory a task names, without resolving links on the computer.

// Bounds of one policy.
const (
	maxMachines  = 64
	maxEntries   = 32
	maxNameRunes = 64
	maxPathRunes = 1024
)

// Rules is the stored policy.
type Rules struct {
	// Default replaces the profile's default for starts whose caller named no launcher, model or tier.
	Default *Default `json:"default,omitempty"`
	// Machines is each computer's scope, by computer id.
	Machines map[string]Scope `json:"machines,omitempty"`
}

// Default is a temporary default: a tier of the model profile in use, or a model id, until ExpiresAt (RFC 3339;
// absent: until the owner clears it). Expired, it is no default and starts fall back to the profile's.
type Default struct {
	Tier      string     `json:"tier,omitempty"`
	Model     string     `json:"model,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Scope is what one computer takes. Every set list has to fit: a directory under none of AllowCwd, under any of
// DenyCwd, a launcher matching DenyLaunchers or missing from AllowLaunchers, or a task carrying any of DenyTags or
// none of AllowTags is refused. WorkspaceHint carries concise non-sensitive placement guidance for models.
type Scope struct {
	AllowCwd       []string `json:"allow_cwd,omitempty"`
	DenyCwd        []string `json:"deny_cwd,omitempty"`
	AllowTags      []string `json:"allow_tags,omitempty"`
	DenyTags       []string `json:"deny_tags,omitempty"`
	AllowLaunchers []string `json:"allow_launchers,omitempty"`
	DenyLaunchers  []string `json:"deny_launchers,omitempty"`
	WorkspaceHint  string   `json:"workspace_hint,omitempty"`
}

// UnmarshalJSON refuses unknown fields: a misspelt limit would otherwise leave a computer open without a word.
func (r *Rules) UnmarshalJSON(data []byte) error {
	type plain Rules
	var raw plain
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return fmt.Errorf("launch_policy: %w", err)
	}
	*r = Rules(raw)
	return nil
}

// Empty reports whether r changes nothing.
func (r *Rules) Empty() bool { return r == nil || r.Default == nil && len(r.Machines) == 0 }

// Merge is what a write of r leaves stored over old: absent keeps old, an empty policy clears it.
func (r *Rules) Merge(old *Rules) *Rules {
	switch {
	case r == nil:
		return old
	case r.Empty():
		return nil
	}
	return r
}

// Validate checks a policy before it is stored; nil and empty policies are valid (they keep or clear).
func (r *Rules) Validate(now time.Time) error {
	if r.Empty() {
		return nil
	}
	if d := r.Default; d != nil {
		switch tier, model := strings.TrimSpace(d.Tier), strings.TrimSpace(d.Model); {
		case tier == "" && model == "":
			return errors.New("launch_policy.default must name a tier or a model")
		case tier != "" && model != "":
			return errors.New("launch_policy.default names a tier or a model, not both")
		case tier != "" && !validName(d.Tier):
			return fmt.Errorf("launch_policy.default.tier must be 1 to %d characters without spaces at its ends", maxNameRunes)
		case model != "" && !proto.ValidModelID(d.Model):
			return fmt.Errorf("launch_policy.default.model %q is not a model id: %s", d.Model, proto.ModelIDRule)
		case d.ExpiresAt != nil && !d.ExpiresAt.After(now):
			return errors.New("launch_policy.default.expires_at must be in the future")
		}
	}
	if len(r.Machines) > maxMachines {
		return fmt.Errorf("launch_policy.machines has %d computers; at most %d", len(r.Machines), maxMachines)
	}
	for _, id := range slices.Sorted(maps.Keys(r.Machines)) {
		if !validName(id) {
			return fmt.Errorf("launch_policy.machines has a computer id %q; ids are 1 to %d characters", id, maxNameRunes)
		}
		if err := r.Machines[id].validate("launch_policy.machines[" + id + "]"); err != nil {
			return err
		}
	}
	return nil
}

const maxHintRunes = 240

func (s Scope) validate(at string) error {
	if len(s.AllowCwd)+len(s.DenyCwd)+len(s.AllowTags)+len(s.DenyTags)+len(s.AllowLaunchers)+len(s.DenyLaunchers) == 0 && strings.TrimSpace(s.WorkspaceHint) == "" {
		return fmt.Errorf("%s must name at least one of allow_cwd, deny_cwd, allow_tags, deny_tags, allow_launchers, deny_launchers or workspace_hint", at)
	}
	for i, list := range [][]string{s.AllowCwd, s.DenyCwd} {
		name := [...]string{"allow_cwd", "deny_cwd"}[i]
		if len(list) > maxEntries {
			return fmt.Errorf("%s.%s has %d entries; at most %d", at, name, len(list), maxEntries)
		}
		for _, p := range list {
			if !validPrefix(p) {
				return fmt.Errorf("%s.%s has %q; each entry is an absolute directory or one under ~", at, name, p)
			}
		}
	}
	for i, list := range [][]string{s.AllowTags, s.DenyTags, s.AllowLaunchers, s.DenyLaunchers} {
		name := [...]string{"allow_tags", "deny_tags", "allow_launchers", "deny_launchers"}[i]
		if len(list) > maxEntries {
			return fmt.Errorf("%s.%s has %d entries; at most %d", at, name, len(list), maxEntries)
		}
		for _, item := range list {
			if !validName(item) || strings.ContainsFunc(item, unicode.IsSpace) {
				return fmt.Errorf("%s.%s has %q; each entry is 1 to %d characters without spaces", at, name, item, maxNameRunes)
			}
		}
	}
	if s.WorkspaceHint != "" {
		if utf8.RuneCountInString(s.WorkspaceHint) > maxHintRunes || s.WorkspaceHint != strings.TrimSpace(s.WorkspaceHint) || strings.ContainsFunc(s.WorkspaceHint, unicode.IsControl) {
			return fmt.Errorf("%s.workspace_hint must be 1 to %d printable characters without leading or trailing spaces", at, maxHintRunes)
		}
	}
	return nil
}

func validName(s string) bool {
	n := utf8.RuneCountInString(s)
	return n > 0 && n <= maxNameRunes && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func validPrefix(p string) bool {
	return p != "" && utf8.RuneCountInString(p) <= maxPathRunes && !strings.ContainsFunc(p, unicode.IsControl) &&
		(proto.NodeAbs(p) || p == "~" || strings.HasPrefix(p, "~/"))
}

// Active is the temporary default in force at now; nil when there is none or it has expired.
func (r *Rules) Active(now time.Time) *Default {
	if r == nil || r.Default == nil || r.Default.ExpiresAt != nil && !r.Default.ExpiresAt.After(now) {
		return nil
	}
	return r.Default
}

// Pick is what one start names; an empty field is left to the profile.
type Pick struct{ Launcher, Model, Tier string }

// Start is what a start runs on, strongest first: the caller's own pick when it named a launcher, a model or a tier;
// else the temporary default while it is in force at now (ok, with a note for the task's why); else the caller's
// empty pick, which the profile's default fills.
func (r *Rules) Start(caller Pick, now time.Time) (pick Pick, note string, ok bool) {
	d := r.Active(now)
	if d == nil || caller.Launcher != "" || caller.Model != "" || caller.Tier != "" {
		return caller, "", false
	}
	pick = Pick{Tier: strings.TrimSpace(d.Tier), Model: strings.TrimSpace(d.Model)}
	note = "launch policy: tier " + pick.Tier
	if pick.Tier == "" {
		note = "launch policy: model " + pick.Model
	}
	if d.ExpiresAt != nil {
		note += " until " + d.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return pick, note, true
}

// Dispatch is one piece of work offered to a computer: its id and home (which ~ in a scope stands for), the
// directory the work would run in, its resolved launcher (when known), and its tags.
type Dispatch struct {
	Machine, Home, Cwd, Launcher string
	Tags                         []string
}

// TaskTags are the tags a task carries for scope rules, from what it already says about its kind of work, never its
// words: role:<role>, readonly or writable, and project:<project> and repo:<repo> when it has them.
func TaskTags(role string, readonly bool, project, repo string) []string {
	tags := []string{"role:" + role, "writable"}
	if readonly {
		tags[1] = "readonly"
	}
	if project != "" {
		tags = append(tags, "project:"+project)
	}
	if repo != "" {
		tags = append(tags, "repo:"+repo)
	}
	return tags
}

// Admit says why the scope of d's computer refuses it; nil when that computer has no scope or d fits it. Denials
// come first. Where a rule cannot be read for sure it refuses: a deny list matches regardless of case, an allow list
// exactly (Windows paths always regardless of case), and a ~ the computer's unknown home leaves open matches every
// denial and no allowance.
func (r *Rules) Admit(d Dispatch) error {
	if r == nil {
		return nil
	}
	s, ok := r.Machines[d.Machine]
	if !ok {
		return nil
	}
	args := func(more i18n.Args) i18n.Args {
		more["machine"] = i18n.Verbatim(d.Machine)
		return more
	}
	cwd := strings.TrimSpace(d.Cwd)
	if len(s.AllowCwd)+len(s.DenyCwd) > 0 {
		if cwd = proto.ExpandHome(cwd, d.Home); !proto.NodeAbs(cwd) {
			return i18n.Err("launchpolicy.cwd_required", args(i18n.Args{}))
		}
	}
	for _, p := range s.DenyCwd {
		if within(cwd, proto.ExpandHome(p, d.Home), true) {
			return i18n.Err("launchpolicy.cwd_denied", args(i18n.Args{"cwd": i18n.Verbatim(cwd), "prefix": i18n.Verbatim(p)}))
		}
	}
	if len(s.AllowCwd) > 0 && !slices.ContainsFunc(s.AllowCwd, func(p string) bool {
		return within(cwd, proto.ExpandHome(p, d.Home), false)
	}) {
		return i18n.Err("launchpolicy.cwd_outside", args(i18n.Args{"cwd": i18n.Verbatim(cwd), "allowed": i18n.Verbatim(strings.Join(s.AllowCwd, ", "))}))
	}
	for _, tag := range d.Tags {
		if slices.ContainsFunc(s.DenyTags, func(deny string) bool { return strings.EqualFold(deny, tag) }) {
			return i18n.Err("launchpolicy.tag_denied", args(i18n.Args{"tag": i18n.Verbatim(tag)}))
		}
	}
	if len(s.AllowTags) > 0 && !slices.ContainsFunc(d.Tags, func(tag string) bool {
		return slices.ContainsFunc(s.AllowTags, func(allow string) bool { return strings.EqualFold(allow, tag) })
	}) {
		return i18n.Err("launchpolicy.tag_required", args(i18n.Args{
			"allowed": i18n.Verbatim(strings.Join(s.AllowTags, ", ")), "tags": i18n.Verbatim(strings.Join(d.Tags, ", ")),
		}))
	}
	if launcher := strings.TrimSpace(d.Launcher); launcher != "" {
		if slices.ContainsFunc(s.DenyLaunchers, func(deny string) bool { return strings.EqualFold(deny, launcher) }) {
			return i18n.Err("launchpolicy.launcher_denied", args(i18n.Args{"launcher": i18n.Verbatim(launcher)}))
		}
		if len(s.AllowLaunchers) > 0 && !slices.ContainsFunc(s.AllowLaunchers, func(allow string) bool { return strings.EqualFold(allow, launcher) }) {
			return i18n.Err("launchpolicy.launcher_required", args(i18n.Args{
				"launcher": i18n.Verbatim(launcher), "allowed": i18n.Verbatim(strings.Join(s.AllowLaunchers, ", ")),
			}))
		}
	}
	return nil
}

// within says whether dir is prefix or a directory under it, in the node's own path syntax. For a denial (deny) case
// never counts and a prefix still under ~ (the home was unknown) matches; for an allowance it does not.
func within(dir, prefix string, deny bool) bool {
	if !proto.NodeAbs(prefix) {
		return deny
	}
	dir, prefix = proto.NodeClean(dir), proto.NodeClean(prefix)
	sep, fold := "/", deny
	if proto.WindowsPath(prefix) {
		sep, fold = `\`, true
	}
	if fold {
		dir, prefix = strings.ToLower(dir), strings.ToLower(prefix)
	}
	return dir == prefix || strings.HasPrefix(dir, strings.TrimSuffix(prefix, sep)+sep)
}
