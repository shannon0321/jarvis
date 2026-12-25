package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// DraftContext fetches the prompt context published by the extensions.
func (a inboxDomainHost) DraftContext(ctx context.Context) (assistantwire.ExtensionContextResult, error) {
	var result assistantwire.ExtensionContextResult
	err := a.s.appCall(ctx, AppPlugins, PluginsInboxContext, map[string]any{}, &result)
	return result, err
}
