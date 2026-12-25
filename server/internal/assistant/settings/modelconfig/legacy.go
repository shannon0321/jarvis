package modelconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// legacyKey is the background model group's provider, the first model key persona_settings had. It keeps its value
// (one provider ID) and its answers; models.kb changes the same binding with every field.
const legacyKey = "model_config.kb"

func (d *Domain) legacyEntry(u Use) settings.Entry {
	actions := []string{"get", "set", "test"}
	return settings.Entry{
		Setting: assistantwire.Setting{Key: legacyKey, Title: d.deps.Name(i18n.En, u.ID), Actions: actions,
			About: "provider for this background model group; get returns the effective provider, model, effort and revision plus valid provider IDs; set applies immediately, returns before → after, and a provider change clears the old provider's model, effort and permission mode; test makes one bounded connection request and saves no model-group setting",
			Value: "provider ID string from get's purpose.provider_ids (set and test)"},
		Get:   func(ctx context.Context) (string, error) { return d.legacyGet(ctx, u) },
		Title: func(l i18n.Lang) string { return d.deps.Name(l, u.ID) },
		Prepare: func(ctx context.Context, action string, raw json.RawMessage) (*settings.Change, error) {
			switch action {
			case "set":
				return d.legacySet(ctx, u, raw)
			case "test":
				return d.test(ctx, legacyKey, u.ID, raw, "purpose.provider_ids")
			}
			return nil, fmt.Errorf("%s does not take %q (it takes get, set, test)", legacyKey, action)
		},
	}
}

// legacyGet returns only providers compatible with the purpose; neither the purpose nor a provider carries an API key,
// a sealed key, a token or a secret header value.
func (d *Domain) legacyGet(ctx context.Context, u Use) (string, error) {
	p, err := d.deps.Read(ctx, u.ID)
	if err != nil {
		return "", err
	}
	purpose, providers := p.View(ctx)
	raw, err := json.Marshal(map[string]any{"key": legacyKey, "purpose": purpose, "providers": providers})
	return string(raw), err
}

func (d *Domain) legacySet(ctx context.Context, u Use, raw json.RawMessage) (*settings.Change, error) {
	provider, err := providerValue(raw, "purpose.provider_ids")
	if err != nil {
		return nil, err
	}
	value, _ := json.Marshal(provider)
	in := Patch{Provider: value}
	r, err := d.prepare(ctx, u.ID, &in, func(f Facts) error {
		if err := choice(legacyKey, f.ProviderIDs, provider); err != nil {
			return err
		}
		if f.Override.Provider == provider {
			return errUnchanged
		}
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return &settings.Change{Summary: fmt.Sprintf("%s already has provider %s; nothing to change.", legacyKey, provider)}, nil
	}
	if err != nil {
		var f *Failure
		if errors.As(err, &f) {
			return nil, f.Err
		}
		return nil, err
	}
	before, after := r.facts.Effective, r.out.effective
	if after.Model == "" {
		after.Model = r.p.DefaultModel(provider)
	}
	inherited := r.facts.Override.Provider == ""
	card := func(l i18n.Lang) string {
		was := "assistant-settings_tool.model_group_explicit"
		if inherited {
			was = "assistant-settings_tool.model_group_inherited"
		}
		return i18n.T(l, "assistant-settings_tool.change_model_group_provider", i18n.Args{
			"purpose": d.deps.Name(l, u.ID) + " (" + legacyKey + ")",
			"before":  bindingText(l, before) + " (" + i18n.T(l, was) + ")",
			"after":   bindingText(l, after) + " (" + i18n.T(l, "assistant-settings_tool.model_group_explicit") + ")",
		})
	}
	return &settings.Change{Card: card, Apply: func(ctx context.Context) (string, error) {
		if f := d.commit(ctx, u, in); f != nil {
			switch f.Status {
			case http.StatusConflict:
				return "", fmt.Errorf("the model group or its providers changed after the card was shown, so nothing was saved: %w", approval.ErrStale)
			case http.StatusBadRequest:
				return "", fmt.Errorf("%w: revalidate the approved model-group provider: %v", approval.ErrNotApplied, f.Err)
			}
			return "", f.Err
		}
		text, err := d.legacyGet(ctx, u)
		if err != nil {
			return fmt.Sprintf("Saved %s, but reading back the saved view failed: %v", legacyKey, err), nil
		}
		return text, nil
	}}, nil
}
