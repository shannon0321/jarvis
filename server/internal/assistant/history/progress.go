package history

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
)

// TranscriptCount measures a complete canonical page. Coverage that needs
// extra pages is left unmeasured by this optional observation.
func (d *Domain) TranscriptCount(ctx context.Context, machine, session string) (conversationlog.EntryCount, bool) {
	var result struct {
		Page
		StrictRead bool `json:"strict_read"`
	}
	err := d.Read(ctx, machine, assistantwire.DeviceSessionItems,
		Params{SessionID: session, Limit: 500, LazyImages: true, Strict: true, SourceRows: true}, &result)
	if err != nil || !result.StrictRead || result.Partial || result.History == "" ||
		result.FromSeq == nil || *result.FromSeq != 0 || result.ToSeq == nil ||
		result.HasMore == nil || *result.HasMore {
		return conversationlog.EntryCount{}, false
	}
	return conversationlog.EntryCount{History: result.History, Entries: len(result.Items)}, true
}
