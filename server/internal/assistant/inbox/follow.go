package inbox

// Who wrote an item's title and summary (InboxItem.TitleBy).
const (
	TitleByModel     = "model"     // the grouping model
	TitleByRules     = "rules"     // the connector's fallback grouping
	TitleByAssistant = "assistant" // a title preserved from an older Inbox row
	TitleByUser      = "user"      // the user
	TitleByMerged    = "merged"    // the model, for rows the user merged (merge_title.go): grouping leaves it alone
)

// State keys (InboxItem.Now). The apps put each in words; "" (an older hub) leaves them on their own state words.
const (
	NowNeedsYou       = "needs_you"       // needs the user, nothing prepared
	NowFYI            = "fyi"             // worth knowing
	NowFolded         = "folded"          // folded
	NowDoneReplied    = "done_replied"    // done: the user replied
	NowDoneManager    = "done_manager"    // done by the manager
	NowDoneUser       = "done_user"       // done: the user marked it done
	NowDoneRead       = "done_read"       // done: read elsewhere
	NowDoneDismissed  = "done_dismissed"  // done: the user dismissed it
	NowDoneMuted      = "done_muted"      // done: muted (done_by read; the newest done entry has By "muted")
	NowDoneSuperseded = "done_superseded" // done: a newer item took its place
)

// nowKey is the item's state key, from the item alone (no clock, no settings: the list memo holds,
// items.go). An unknown done_by has no mapped key: leave Now empty so the apps keep their own done words.
func (it *InboxItem) nowKey() string {
	if !it.open() {
		// Replied and superseded filings do not add a done entry, so an old muted entry is stale for them.
		if it.DoneBy == "read" {
			for i := len(it.Chain) - 1; i >= 0; i-- {
				if it.Chain[i].Kind != ChainDone {
					continue
				}
				if it.Chain[i].By == DoneByMuted {
					return NowDoneMuted
				}
				break // only the newest done entry describes this filing
			}
		}
		switch it.DoneBy {
		case "replied":
			return NowDoneReplied
		case doneByManager:
			return NowDoneManager
		case "user":
			return NowDoneUser
		case "read":
			return NowDoneRead
		case "dismissed":
			return NowDoneDismissed
		case "superseded":
			return NowDoneSuperseded
		default:
			return ""
		}
	}
	if it.Tier == TierNoise {
		return NowFolded
	}
	if it.Tier == TierFYI {
		return NowFYI
	}
	return NowNeedsYou
}
