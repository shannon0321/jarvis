// Package assetrecovery implements configuration-driven recovery for model
// turns rejected due to restricted-asset access policy conflicts.
//
// When a turn fails with an error matching configured patterns, the recovery
// workflow extracts rejected asset identifiers, isolates the polluted turn via
// native thread rollback (or falls back to a clean thread), keeps the active
// model and effort unchanged, and retries with explicit instructions to skip
// the restricted resources.
package assetrecovery

import (
	"regexp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
)

const (
	maxEntities    = 20
	maxEntityRunes = 240
)

// Config is the per-launcher configuration controlling restricted-asset recovery.
type Config = launchpolicy.RestrictedAssetRecovery

// Matcher holds compiled error and entity extraction regular expressions for an
// enabled restricted-asset recovery policy.
type Matcher struct {
	errorPatterns  []*regexp.Regexp
	entityPatterns []*regexp.Regexp
	maxRetries     int
}

// Compile validates cfg and returns a Matcher when enabled. Disabled policies
// return (nil, nil).
func Compile(cfg Config) (*Matcher, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, nil
	}
	errPatterns := make([]*regexp.Regexp, 0, len(cfg.ErrorPatterns))
	for _, raw := range cfg.ErrorPatterns {
		re, err := regexp.Compile(raw)
		if err != nil {
			return nil, err
		}
		errPatterns = append(errPatterns, re)
	}
	entityPatterns := make([]*regexp.Regexp, 0, len(cfg.EntityPatterns))
	for _, raw := range cfg.EntityPatterns {
		re, err := regexp.Compile(raw)
		if err != nil {
			return nil, err
		}
		entityPatterns = append(entityPatterns, re)
	}
	return &Matcher{
		errorPatterns:  errPatterns,
		entityPatterns: entityPatterns,
		maxRetries:     cfg.EffectiveMaxRetries(),
	}, nil
}

// MaxRetries returns the configured bounded retry limit.
func (m *Matcher) MaxRetries() int {
	if m == nil {
		return 0
	}
	return m.maxRetries
}

// Match reports whether turnError matches any configured error pattern and
// returns deduplicated, safely redacted (defanged) restricted entity summaries
// extracted from it. Local loopback endpoints and HTTP client request-target
// URL suffixes are excluded.
func (m *Matcher) Match(turnError string) ([]string, bool) {
	extracted, matched := m.matchDetailed(turnError)
	if !matched {
		return nil, false
	}
	return uniqueDefangedEntities(extracted), true
}

func (m *Matcher) matchDetailed(turnError string) ([]extractedEntity, bool) {
	if m == nil || strings.TrimSpace(turnError) == "" {
		return nil, false
	}
	matched := false
	for _, re := range m.errorPatterns {
		if re.MatchString(turnError) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}
	return m.extractEntities(turnError), true
}

func (m *Matcher) extractEntities(turnError string) []extractedEntity {
	if len(m.entityPatterns) == 0 {
		return nil
	}
	sanitizedError := stripRequestTargetURLs(turnError)
	var entities []extractedEntity
	seenDefanged := make(map[string]bool)
	seenRaw := make(map[string]bool)
	add := func(raw string) {
		ent, ok := defangCandidate(raw)
		if !ok || ent.defanged == "" {
			return
		}
		if !seenDefanged[ent.defanged] {
			if len(seenDefanged) >= maxEntities {
				return
			}
			seenDefanged[ent.defanged] = true
		}
		key := ent.raw + "\x00" + ent.defanged
		if seenRaw[key] {
			return
		}
		seenRaw[key] = true
		entities = append(entities, ent)
	}
	for _, re := range m.entityPatterns {
		for _, sub := range re.FindAllStringSubmatch(sanitizedError, -1) {
			if len(sub) == 0 {
				continue
			}
			if len(sub) == 1 {
				add(sub[0])
				continue
			}
			for _, capture := range sub[1:] {
				if strings.TrimSpace(capture) != "" {
					add(capture)
				}
			}
		}
	}
	return entities
}

func uniqueDefangedEntities(extracted []extractedEntity) []string {
	if len(extracted) == 0 {
		return nil
	}
	out := make([]string, 0, len(extracted))
	seen := make(map[string]bool, len(extracted))
	for _, ent := range extracted {
		if len(out) >= maxEntities {
			break
		}
		if ent.defanged == "" || seen[ent.defanged] {
			continue
		}
		seen[ent.defanged] = true
		out = append(out, ent.defanged)
	}
	return out
}

// CombineErrorText joins distinct non-empty error text parts for pattern matching.
func CombineErrorText(parts ...string) string {
	var out []string
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return strings.Join(out, "\n")
}

// RollbackValid verifies that a rollback response addresses expectedThread,
// removes failedTurn, and retains only a clean prefix of prevTurns.
func RollbackValid(expectedThread, gotThread, failedTurn string, prevTurns, retainedTurns []string) bool {
	if expectedThread == "" || gotThread != expectedThread || failedTurn == "" {
		return false
	}
	if slices.Contains(retainedTurns, failedTurn) {
		return false
	}
	if len(prevTurns) > 0 && prevTurns[len(prevTurns)-1] == failedTurn && len(retainedTurns) > len(prevTurns)-1 {
		return false
	}
	if len(retainedTurns) > len(prevTurns) {
		return false
	}
	return slices.Equal(retainedTurns, prevTurns[:len(retainedTurns)])
}
