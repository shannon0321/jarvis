package knowledge

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// pageLimit only stops a page that grows without end. Its size costs a reader nothing: a search
	// points at a section, and a read returns a few thousand characters at a time.
	pageLimit            = 60000
	aliasLimit           = 40
	defaultFreshnessDays = 90
	liveVerifyDays       = 7
)

// FreshnessTier classifies how a page is kept fresh from its existing metadata and body.
type FreshnessTier string

const (
	TierOwner    FreshnessTier = "owner"    // rule or user_confirmed-only: never time-based
	TierIncident FreshnessTier = "incident" // past incident record: never expires
	TierCode     FreshnessTier = "code"     // cites file paths and code names: verified by name presence
	TierLive     FreshnessTier = "live"     // live_test or command evidence: verify live when >7d
	TierDate     FreshnessTier = "date"     // docs, people, or code pages without names: date window
)

type EntityKind struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Meaning string `json:"meaning"`
}

func kinds() map[string]EntityKind {
	return map[string]EntityKind{
		"person":     {"entity", "person", "A collaborator and their stable responsibilities."},
		"team":       {"entity", "team", "An organizational unit."},
		"project":    {"entity", "project", "A product or project and its scope."},
		"service":    {"entity", "service", "A running service and its dependencies."},
		"repo":       {"entity", "repo", "A source repository and its entry points."},
		"infra":      {"entity", "infra", "Shared infrastructure."},
		"tool":       {"entity", "tool", "A CLI, SDK, or platform capability."},
		"runbook":    {"runbook", "runbook", "A proven and repeatable procedure."},
		"incident":   {"incident", "incident", "A past event and its findings."},
		"decision":   {"decision", "decision", "A stable architectural choice and its rationale."},
		"qa":         {"qa", "qa", "A short question and its answer."},
		"index":      {"index", "index", "A hand-curated navigation page."},
		"feishu_doc": {"feishu_doc", "reference", "A cached source document."},
	}
}

func evidenceKinds() map[string]string {
	return map[string]string{
		"user_confirmed": "Confirmed by the owner.",
		"doc":            "A source document.",
		"code":           "Versioned source code.",
		"test":           "An automated test.",
		"command":        "A local or platform command.",
		"live_test":      "A verified live operation.",
		"migrated":       "Imported material awaiting confirmation.",
	}
}

func relationKinds() map[string]string {
	return map[string]string{
		"member_of":       "A person belongs to a team.",
		"collaborates_on": "A person works on a project, service or repository.",
		"owns":            "An upstream owner.",
		"maintains":       "An operational or source maintainer.",
		"asks_about":      "An entity the source regularly asks about.",
		"implemented_by":  "A source repository implements this service or project.",
		"runs_on":         "Runtime infrastructure.",
		"depends_on":      "A required dependency.",
		"uses_infra":      "Supporting infrastructure.",
		"uses_tool":       "A tool used by this entity.",
		"has_runbook":     "An authoritative operation guide.",
		"has_decision":    "A relevant architectural choice.",
		"diagnosed_with":  "The entity addressed by this diagnostic procedure.",
		"fixed_by":        "The documentation of a fix.",
		"supports":        "A supporting repository, tool or source.",
		"related_to":      "A relation without a more precise verb.",
	}
}

func statusKinds() map[string]string {
	return map[string]string{
		"current":    "The current record.",
		"deprecated": "Retained for historical reference.",
		"superseded": "Replaced by another entity.",
	}
}

func freshnessDays(kind string) int {
	switch kind {
	case "incident":
		return 0
	case "repo", "service", "project", "qa":
		return 60
	case "person", "team", "tool", "infra", "decision":
		return 180
	default:
		return defaultFreshnessDays
	}
}

func Schema() map[string]any {
	windows := map[string]any{}
	for key := range kinds() {
		if day := freshnessDays(key); day == 0 {
			windows[key] = nil
		} else {
			windows[key] = day
		}
	}
	trusted := slices.DeleteFunc(sortedKeys(evidenceKinds()), func(kind string) bool { return kind == "migrated" })
	return map[string]any{
		"trusted_evidence": trusted,
		"knowledge_fields": []string{"title", "domain", "project", "type", "role", "status", "superseded_by", "summary", "topics",
			"aliases", "relations", "entity_id", "entity_type", "last_confirmed", "source", "summary_updated_at", "summary_source",
			"rule", "applies_to", "until", "disputed", "said"},
		"feishu_agent_fields": slices.Clone(curatorFields),
		"rules": []string{"Entity type determines the generated type, role, and identity.",
			"Relations start or end at the document's entity and use registered endpoints.",
			"Authored records require evidence. Verify new records with Chinese and English queries.",
			"Curators edit source metadata through doc-index. Source synchronization owns source fields.",
			"Keep credentials out of the repository and record stable aliases.",
			"Only the owner changes rule, applies_to, until and said: through the main conversation or Settings."},
		"entity_types": kinds(), "evidence_kinds": evidenceKinds(),
		"relations": relationKinds(), "statuses": statusKinds(),
		"publish_modes": []string{"push", "local"},
		"limits": map[string]any{"stale_after_days": defaultFreshnessDays, "stale_after_days_by_type": windows,
			"max_document_bytes": pageLimit, "max_alias_chars": aliasLimit},
	}
}

func onlySource(sources []string, want string) bool {
	if len(sources) == 0 {
		return false
	}
	for _, s := range sources {
		if s != want {
			return false
		}
	}
	return true
}

func freshnessTier(p Page) FreshnessTier {
	m := p.Metadata
	if m.Rule != "" || onlySource(m.Source, ownerKind) {
		return TierOwner
	}
	if m.EntityType == "incident" {
		return TierIncident
	}
	if hasCodeReferences(p) {
		return TierCode
	}
	if slices.Contains(m.Source, "live_test") || slices.Contains(m.Source, "command") {
		return TierLive
	}
	return TierDate
}

// liveNeedsVerify reports whether a live_test/command page is older than liveVerifyDays and should
// carry a verify-live reminder on read.
func liveNeedsVerify(m Metadata, now time.Time) bool {
	if m.Status != "current" || m.EntityType == "incident" || m.Rule != "" || m.LastConfirmed == "" {
		return false
	}
	if !slices.Contains(m.Source, "live_test") && !slices.Contains(m.Source, "command") {
		return false
	}
	confirmed, err := time.Parse(time.DateOnly, m.LastConfirmed)
	return err == nil && now.UTC().Truncate(24*time.Hour).After(confirmed.AddDate(0, 0, liveVerifyDays))
}

func freshness(p Page, now time.Time) bool {
	return staleByDate(p.Metadata, now, func() FreshnessTier { return freshnessTier(p) })
}

func staleByDate(m Metadata, now time.Time, tier func() FreshnessTier) bool {
	limit := freshnessDays(m.EntityType)
	if m.Status != "current" || m.LastConfirmed == "" || limit == 0 {
		return false
	}
	confirmed, err := time.Parse(time.DateOnly, m.LastConfirmed)
	expired := err != nil || now.UTC().Truncate(24*time.Hour).After(confirmed.AddDate(0, 0, limit))
	// Only an expired date can require scanning the page for code references.
	return expired && tier() == TierDate
}

func hasEvidence(sections []Section) bool {
	return slices.ContainsFunc(sections, isEvidence)
}

func isEvidence(s Section) bool {
	return s.Level == 2 && slices.Contains([]string{"Evidence", "证据", "依据", "验证方式"}, s.Heading)
}

func pageWriteLimit(previousBytes int) int {
	// A page already over the standard limit can still be made smaller.
	return max(pageLimit, previousBytes-1)
}

func validAlias(alias string) bool {
	return strings.TrimSpace(alias) == alias && alias != "" && utf8.RuneCountInString(alias) <= aliasLimit && !strings.ContainsAny(alias, "?!？\r\n")
}

func parseRelation(owner, edge string) (string, string, string) {
	parts := strings.Split(edge, "|")
	from, verb, to := owner, "", ""
	switch len(parts) {
	case 2:
		verb, to = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	case 3:
		from, verb, to = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
	default:
		return "", "", ""
	}
	if from == "self" {
		from = owner
	}
	if to == "self" {
		to = owner
	}
	if from == "" || verb == "" || to == "" {
		return "", "", ""
	}
	return from, verb, to
}
