package prompts

// CodexRestrictedAssetRetry describes the retry prompt rendered after a
// restricted-asset policy rejection rolls back or resets a Codex turn.
type CodexRestrictedAssetRetry struct {
	Entities       []string
	CleanThread    bool
	InitialTask    string
	CurrentRequest string
}

// RenderCodexRestrictedAssetRetry renders the retry prompt instructing the
// model to skip policy-restricted resources and continue the task.
func RenderCodexRestrictedAssetRetry(d CodexRestrictedAssetRetry) string {
	return render("agents/codex_restricted_asset_retry", d)
}
