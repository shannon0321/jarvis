package noderunner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
)

func TestCodexConfigResolvesRestrictedAssetRecoveryFromNodeDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	raw := `{
		"codex-relay": {
			"restricted_asset_recovery": {
				"enabled": true,
				"error_patterns": ["policy_conflict_409"],
				"entity_patterns": ["entity=([^\\s,;]+)"],
				"max_retries": 2
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, launchpolicy.Filename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := CodexConfig("codex", dir, "/fixture/personad", nil, nil, nil)
	if cfg.ResolveRestrictedAssetRecovery == nil {
		t.Fatal("CodexConfig did not wire ResolveRestrictedAssetRecovery")
	}
	policy, ok, err := cfg.ResolveRestrictedAssetRecovery("codex-relay")
	if err != nil || !ok || !policy.Enabled || policy.EffectiveMaxRetries() != 2 {
		t.Fatalf("ResolveRestrictedAssetRecovery(codex-relay) = %+v, ok=%v, err=%v", policy, ok, err)
	}
	if _, ok, err := cfg.ResolveRestrictedAssetRecovery("other-launcher"); err != nil || ok {
		t.Fatalf("ResolveRestrictedAssetRecovery(other-launcher) = ok=%v, err=%v", ok, err)
	}
}
