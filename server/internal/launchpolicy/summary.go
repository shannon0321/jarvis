package launchpolicy

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MachinePolicy is the declarative, privacy-safe policy view surfaced for a computer in machines_list and
// task planning summaries. Any home directory prefix is abbreviated to ~ so raw user paths never leak.
type MachinePolicy struct {
	Trust          string   `json:"trust,omitempty"`
	AllowLaunchers []string `json:"allow_launchers,omitempty"`
	DenyLaunchers  []string `json:"deny_launchers,omitempty"`
	AllowCwd       []string `json:"allow_cwd,omitempty"`
	DenyCwd        []string `json:"deny_cwd,omitempty"`
	AllowTags      []string `json:"allow_tags,omitempty"`
	DenyTags       []string `json:"deny_tags,omitempty"`
	WorkspaceHint  string   `json:"workspace_hint,omitempty"`
}

// MachinePolicy returns the declarative policy view for machine, or nil when neither workTrust nor a
// configured machine scope applies. Raw home paths are abbreviated to ~ before exposure.
func (r *Rules) MachinePolicy(machine, home string, workTrust bool) *MachinePolicy {
	var scope Scope
	var hasScope bool
	if r != nil {
		scope, hasScope = r.Machines[machine]
	}
	if !workTrust && !hasScope {
		return nil
	}
	out := &MachinePolicy{
		AllowLaunchers: slices.Clone(scope.AllowLaunchers),
		DenyLaunchers:  slices.Clone(scope.DenyLaunchers),
		AllowCwd:       sanitizePaths(scope.AllowCwd, home),
		DenyCwd:        sanitizePaths(scope.DenyCwd, home),
		AllowTags:      slices.Clone(scope.AllowTags),
		DenyTags:       slices.Clone(scope.DenyTags),
		WorkspaceHint:  sanitizeHint(scope.WorkspaceHint, home),
	}
	if workTrust {
		out.Trust = "work"
	}
	return out
}

// CompactSummary formats p into a short single-line policy string for machine summaries.
func (p *MachinePolicy) CompactSummary() string {
	if p == nil {
		return ""
	}
	var parts []string
	if p.Trust != "" {
		parts = append(parts, "trust="+p.Trust)
	}
	if len(p.AllowLaunchers) > 0 {
		parts = append(parts, "allow_launchers="+strings.Join(p.AllowLaunchers, ","))
	}
	if len(p.DenyLaunchers) > 0 {
		parts = append(parts, "deny_launchers="+strings.Join(p.DenyLaunchers, ","))
	}
	if len(p.AllowCwd) > 0 {
		parts = append(parts, "allow_cwd="+strings.Join(p.AllowCwd, ","))
	}
	if len(p.DenyCwd) > 0 {
		parts = append(parts, "deny_cwd="+strings.Join(p.DenyCwd, ","))
	}
	if len(p.AllowTags) > 0 {
		parts = append(parts, "allow_tags="+strings.Join(p.AllowTags, ","))
	}
	if len(p.DenyTags) > 0 {
		parts = append(parts, "deny_tags="+strings.Join(p.DenyTags, ","))
	}
	if p.WorkspaceHint != "" {
		parts = append(parts, "hint="+p.WorkspaceHint)
	}
	return strings.Join(parts, "; ")
}

// RecoveryRuleText formats active launch policy rules for compaction recovery without leaking raw home paths.
func (r *Rules) RecoveryRuleText(now time.Time, homes map[string]string) string {
	if r == nil {
		return ""
	}
	var lines []string
	if d := r.Active(now); d != nil {
		target := "tier " + strings.TrimSpace(d.Tier)
		if strings.TrimSpace(d.Tier) == "" {
			target = "model " + strings.TrimSpace(d.Model)
		}
		if d.ExpiresAt != nil {
			lines = append(lines, fmt.Sprintf("default=%s (until %s)", target, d.ExpiresAt.UTC().Format(time.RFC3339)))
		} else {
			lines = append(lines, "default="+target)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.Machines)) {
		mp := r.MachinePolicy(id, homes[id], false)
		if sum := mp.CompactSummary(); sum != "" {
			lines = append(lines, fmt.Sprintf("machine %s: %s", id, sum))
		}
	}
	return strings.Join(lines, " | ")
}

func sanitizePaths(paths []string, home string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = SanitizePath(p, home)
	}
	return out
}

// SanitizePath abbreviates home (and common OS user home directory prefixes) to ~ so exposed machine policies
// never leak raw usernames or private home prefixes.
func SanitizePath(p, home string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "~" || strings.HasPrefix(p, "~/") {
		return p
	}
	clean := proto.NodeClean(p)
	if h := strings.TrimSpace(home); h != "" && proto.NodeAbs(h) {
		hc := proto.NodeClean(h)
		if proto.WindowsPath(hc) {
			if strings.EqualFold(clean, hc) {
				return "~"
			}
			prefix := strings.TrimSuffix(hc, `\`) + `\`
			if len(clean) > len(prefix) && strings.EqualFold(clean[:len(prefix)], prefix) {
				return "~/" + strings.ReplaceAll(clean[len(prefix):], `\`, "/")
			}
		} else {
			if clean == hc {
				return "~"
			}
			prefix := strings.TrimSuffix(hc, "/") + "/"
			if rest, ok := strings.CutPrefix(clean, prefix); ok {
				return "~/" + rest
			}
		}
	}
	if rest, ok := cutGenericPOSIXHome(clean); ok {
		return rest
	}
	if rest, ok := cutGenericWindowsHome(clean); ok {
		return rest
	}
	return clean
}

func sanitizeHint(hint, home string) string {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return ""
	}
	if h := strings.TrimSpace(home); h != "" && proto.NodeAbs(h) {
		hc := strings.TrimSuffix(strings.TrimSuffix(proto.NodeClean(h), "/"), `\`)
		if hc != "" {
			hint = strings.ReplaceAll(hint, hc, "~")
		}
	}
	return hint
}

func cutGenericPOSIXHome(clean string) (string, bool) {
	for _, root := range []string{"/home/", "/Users/"} {
		rest, ok := strings.CutPrefix(clean, root)
		if !ok || rest == "" {
			continue
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			tail := rest[idx+1:]
			if tail == "" {
				return "~", true
			}
			return "~/" + tail, true
		}
		return "~", true
	}
	return "", false
}

func cutGenericWindowsHome(clean string) (string, bool) {
	if !proto.WindowsPath(clean) || len(clean) < 10 {
		return "", false
	}
	low := strings.ToLower(clean)
	if !strings.HasPrefix(low[1:], `:\users\`) {
		return "", false
	}
	rest := clean[len(`C:\Users\`):]
	if rest == "" {
		return "", false
	}
	if idx := strings.IndexByte(rest, '\\'); idx >= 0 {
		tail := strings.ReplaceAll(rest[idx+1:], `\`, "/")
		if tail == "" {
			return "~", true
		}
		return "~/" + tail, true
	}
	return "~", true
}
