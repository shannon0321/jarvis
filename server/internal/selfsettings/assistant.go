package selfsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// assistant.name: what the calling manager's assistant is called, its name in the hub's roster.

// AssistantName is what assistant.name needs of the hub.
type AssistantName struct {
	// Current is the manager's name in the roster.
	Current func(context.Context) (string, error)
	// Rename gives the manager a name, as PATCH /api/v1/managers/{id} does.
	Rename func(ctx context.Context, name string) error
}

// Setting is assistant.name.
func (a AssistantName) Setting(l i18n.Lang) Setting {
	title := tableText(l, "title_assistant_name")
	// get is the name of its own; none while it only has a placeholder.
	get := func(ctx context.Context) (string, error) {
		name, err := a.Current(ctx)
		if err != nil || !identity.Named(name) {
			return OrNone(""), err
		}
		return name, nil
	}
	return Setting{Key: "assistant.name", Title: title, About: prompts.RenderNameSetting(false), Value: "a name",
		Risk: RiskNormal, Applies: "at once, in every app",
		Schema: json.RawMessage(`{"type":"string","minLength":1,"maxLength":40}`), Get: get,
		Set: func(ctx context.Context, raw json.RawMessage) (*Change, error) {
			var val string
			if err := json.Unmarshal(raw, &val); err != nil {
				return nil, errors.New("value must be a name")
			}
			name, err := identity.Name(val)
			var refused *identity.NameError
			if errors.As(err, &refused) && refused.Code == identity.CodeReservedName {
				return nil, fmt.Errorf("%q is the app's own name, not one for an assistant: ask for another", refused.Name)
			} else if err != nil {
				return nil, err
			}
			before, err := a.Current(ctx)
			if err != nil {
				return nil, err
			}
			if before == name {
				return &Change{Summary: tableText(l, "no_change", i18n.Args{"title": title})}, nil
			}
			was, err := get(ctx)
			if err != nil {
				return nil, err
			}
			return &Change{Summary: tableText(l, "change", i18n.Args{"title": title, "before": was, "after": name}),
				Apply: func(ctx context.Context, _ map[string]string) (string, error) { return "", a.Rename(ctx, name) }}, nil
		}}
}
