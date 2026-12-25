package launchpolicy

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// DefaultRestrictedAssetMaxRetries is used when restricted_asset_recovery
	// is enabled with max_retries omitted or zero.
	DefaultRestrictedAssetMaxRetries = 1
	// MaxRestrictedAssetRetries caps automatic retries to prevent retry loops.
	MaxRestrictedAssetRetries = 3
)

// RestrictedAssetRecovery configures automatic rollback and clean retry when a
// model gateway rejects a turn for a restricted-asset policy conflict.
type RestrictedAssetRecovery struct {
	Enabled        bool     `json:"enabled"`
	ErrorPatterns  []string `json:"error_patterns,omitempty"`
	EntityPatterns []string `json:"entity_patterns,omitempty"`
	MaxRetries     int      `json:"max_retries,omitempty"`
}

// Validate checks bounds and regular expression syntax without echoing raw
// configuration patterns in returned errors.
func (r RestrictedAssetRecovery) Validate() error {
	if r.MaxRetries < 0 || r.MaxRetries > MaxRestrictedAssetRetries {
		return fmt.Errorf("max_retries must be between 0 and %d", MaxRestrictedAssetRetries)
	}
	if r.Enabled && len(r.ErrorPatterns) == 0 {
		return errors.New("enabled recovery requires at least one error pattern")
	}
	for i, pattern := range r.ErrorPatterns {
		if strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("error_patterns[%d] is empty", i)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("error_patterns[%d] is not a valid regular expression", i)
		}
	}
	for i, pattern := range r.EntityPatterns {
		if strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("entity_patterns[%d] is empty", i)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("entity_patterns[%d] is not a valid regular expression", i)
		}
	}
	return nil
}

// EffectiveMaxRetries returns the bounded retry limit for an enabled policy.
func (r RestrictedAssetRecovery) EffectiveMaxRetries() int {
	if r.MaxRetries <= 0 {
		return DefaultRestrictedAssetMaxRetries
	}
	if r.MaxRetries > MaxRestrictedAssetRetries {
		return MaxRestrictedAssetRetries
	}
	return r.MaxRetries
}

// Clone returns a deep copy of r, or nil when r is nil.
func (r *RestrictedAssetRecovery) Clone() *RestrictedAssetRecovery {
	if r == nil {
		return nil
	}
	cp := *r
	cp.ErrorPatterns = slices.Clone(r.ErrorPatterns)
	cp.EntityPatterns = slices.Clone(r.EntityPatterns)
	return &cp
}

// ReadRestrictedAssetRecovery loads and validates the optional
// restricted_asset_recovery entry for launcher name from launcher-environment.json.
// The boolean return is false when the file, launcher entry, or policy is absent
// or disabled.
func ReadRestrictedAssetRecovery(root, name string) (RestrictedAssetRecovery, bool, error) {
	p, err := read(root, name)
	if err != nil {
		return RestrictedAssetRecovery{}, false, err
	}
	if p.RestrictedAssetRecovery == nil || !p.RestrictedAssetRecovery.Enabled {
		return RestrictedAssetRecovery{}, false, nil
	}
	return *p.RestrictedAssetRecovery.Clone(), true, nil
}
