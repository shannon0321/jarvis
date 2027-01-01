package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Keep the persisted key and the gateway bindings. JSON decoding ignores
// legacy machine, direction and launcher limits, including nested overrides.
const admissionSettingsKey = "assistant.admission"
const admissionSettingsFresh = 5 * time.Second

type AdmissionSettings struct {
	Enabled     *bool           `json:"enabled,omitempty"`
	QuotaGroups []LauncherGroup `json:"quota_groups,omitempty"`
}

// UnmarshalJSON imports only quota bindings from legacy launcher groups.
// Write quota_groups separately: a manager reading launcher_groups during
// rollback would interpret an absent cap as zero and block every launch.
func (cfg *AdmissionSettings) UnmarshalJSON(raw []byte) error {
	type settings AdmissionSettings
	var in struct {
		settings
		Legacy []LauncherGroup `json:"launcher_groups"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	*cfg = AdmissionSettings(in.settings)
	if cfg.QuotaGroups == nil {
		for _, group := range in.Legacy {
			if group.QuotaPool != nil {
				cfg.QuotaGroups = append(cfg.QuotaGroups, group)
			}
		}
	}
	return nil
}

type LauncherGroup struct {
	Name      string            `json:"name"`
	Launchers []string          `json:"launchers"`
	QuotaPool *GatewayQuotaPool `json:"quota_pool,omitempty"`
}

// launcherGroup is the group launcher belongs to; false when no group names it.
func (cfg AdmissionSettings) launcherGroup(launcher string) (LauncherGroup, bool) {
	launcher = strings.TrimSpace(launcher)
	if launcher == "" {
		return LauncherGroup{}, false
	}
	for _, g := range cfg.QuotaGroups {
		for _, name := range g.Launchers {
			if strings.TrimSpace(name) == launcher {
				return g, true
			}
		}
	}
	return LauncherGroup{}, false
}

type admissionBook struct {
	mu     sync.Mutex
	cached *AdmissionSettings
	at     time.Time
}

func (s *Service) admissionSettings(ctx context.Context) AdmissionSettings {
	b := &s.admission
	b.mu.Lock()
	if b.cached != nil && time.Since(b.at) < admissionSettingsFresh {
		v := *b.cached
		b.mu.Unlock()
		return v
	}
	b.mu.Unlock()
	var v AdmissionSettings
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, admissionSettingsKey, &v); err != nil {
			s.logf("admission: settings: %v", err)
		}
	}
	b.mu.Lock()
	cp := v
	b.cached, b.at = &cp, time.Now()
	b.mu.Unlock()
	return v
}

func (s *Service) getAdmission(ctx context.Context) (string, error) {
	raw, err := json.Marshal(s.admissionSettings(ctx))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *Service) setAdmission(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	var in AdmissionSettings
	if err := json.Unmarshal(v, &in); err != nil {
		return nil, fmt.Errorf("value must be an AdmissionSettings JSON object: %v", err)
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	before, _ := json.Marshal(s.admissionSettings(ctx))
	after, _ := json.Marshal(in)
	if bytes.Equal(before, after) {
		return &ownChange{summary: "assistant.admission did not change"}, nil
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_admission", i18n.Args{
			"before": clipped(l, string(before)), "after": clipped(l, string(after))})
	},
		apply: func(ctx context.Context) (string, error) {
			if err := s.putSetting(ctx, admissionSettingsKey, &in); err != nil {
				return "", err
			}
			// The next quota check must see the approved bindings.
			s.admission.mu.Lock()
			s.admission.cached, s.admission.at = nil, time.Time{}
			s.admission.mu.Unlock()
			return "assistant.admission updated.", nil
		}}, nil
}

func (cfg AdmissionSettings) validate() error {
	names, members := map[string]bool{}, map[string]string{}
	for _, g := range cfg.QuotaGroups {
		name := strings.TrimSpace(g.Name)
		if name == "" || len(g.Launchers) == 0 {
			return fmt.Errorf("quota_groups entries need a name and at least one launcher")
		}
		if names[name] {
			return fmt.Errorf("quota_groups: the name %q is used twice", name)
		}
		names[name] = true
		if g.QuotaPool == nil || !g.QuotaPool.Valid() {
			return fmt.Errorf("quota_groups: quota_pool needs a usage source ID and provider claude or codex")
		}
		for _, l := range g.Launchers {
			l = strings.TrimSpace(l)
			if l == "" {
				return fmt.Errorf("quota_groups: %q lists an empty launcher name", name)
			}
			if other, ok := members[l]; ok {
				return fmt.Errorf("quota_groups: launcher %q is in both %q and %q; a launcher belongs to one group", l, other, name)
			}
			members[l] = name
		}
	}
	return nil
}
