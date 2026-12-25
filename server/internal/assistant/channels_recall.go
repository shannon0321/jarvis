package assistant

import (
	"github.com/shannon0321/jarvis/server/internal/channel"
)

// recalledResult is the end of a run whose message the owner recalled: no answer, its progress message closed.
func recalledResult() *channel.Result { return &channel.Result{Quiet: true, End: channel.EndRecalled} }
