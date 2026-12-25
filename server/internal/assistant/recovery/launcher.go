package recovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// assistant.launcher, the launcher Persona's conversations start with by default (the main conversation's too unless
// its own model setting names another): what get answers, and which launcher a set names. Its change is saved
// through Change.

// LauncherText is assistant.launcher's get: now, the launcher in effect, and those the assistant's computer offers
// (listErr: they could not be listed).
func LauncherText(now string, available []proto.Launcher, listErr error) string {
	d := prompts.RecoveryLaunchers{Now: now}
	if listErr != nil {
		d.Err = listErr.Error()
	}
	for _, l := range available {
		d.Available = append(d.Available, prompts.RecoveryLauncher{Name: l.Name, Model: l.Model})
	}
	return prompts.RenderRecoveryLaunchers(d)
}

// PickLauncher is the launcher assistant.launcher's set names in raw, one of those the assistant's computer offers
// (listErr: they could not be listed); "" when it is now, the one in effect.
func PickLauncher(raw json.RawMessage, now string, available []proto.Launcher, listErr error) (string, error) {
	var name string
	if err := json.Unmarshal(raw, &name); err != nil || strings.TrimSpace(name) == "" {
		return "", errors.New("value must be a launcher name")
	}
	name = strings.TrimSpace(name)
	if proto.IsExternalLauncher(name) {
		return "", i18n.Err("external-adapter.purpose_unsupported")
	}
	if listErr != nil {
		return "", listErr
	}
	if !slices.ContainsFunc(available, func(l proto.Launcher) bool { return l.Name == name }) {
		return "", fmt.Errorf("no launcher %q on the assistant's machine (get lists them): %w", name, i18n.Err("assistant-models.err_provider_unsupported"))
	}
	if name == now {
		return "", nil
	}
	return name, nil
}
