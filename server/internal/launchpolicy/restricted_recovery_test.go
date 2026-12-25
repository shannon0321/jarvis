package launchpolicy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRestrictedAssetRecoveryReadsAndValidatesLauncherConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if _, ok, err := ReadRestrictedAssetRecovery(root, "codex-relay"); err != nil || ok {
		t.Fatalf("missing file: ok=%v err=%v", ok, err)
	}

	raw := `{
		"codex-relay": {
			"env": {"CUSTOM_FLAG": "1"},
			"restricted_asset_recovery": {
				"enabled": true,
				"error_patterns": ["409\\s+Conflict", "policy_conflict_409"],
				"entity_patterns": ["entity=([^\\s,;]+)", "(https://docs\\.example\\.test/[^\\s,;]+)"]
			}
		},
		"codex-multi": {
			"restricted_asset_recovery": {
				"enabled": true,
				"error_patterns": ["policy_conflict_409"],
				"max_retries": 3
			}
		},
		"codex-off": {
			"restricted_asset_recovery": {
				"enabled": false
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(root, Filename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	// Existing environment override loading must remain compatible with restricted_asset_recovery.
	env, err := Apply(root, "codex-relay", []string{"PATH=/bin"})
	if err != nil || !slices.Contains(env, "CUSTOM_FLAG=1") {
		t.Fatalf("Apply with restricted_asset_recovery: env=%v err=%v", env, err)
	}

	got, ok, err := ReadRestrictedAssetRecovery(root, "codex-relay")
	if err != nil || !ok {
		t.Fatalf("codex-relay: ok=%v err=%v", ok, err)
	}
	if !got.Enabled || got.EffectiveMaxRetries() != DefaultRestrictedAssetMaxRetries || len(got.ErrorPatterns) != 2 || len(got.EntityPatterns) != 2 {
		t.Fatalf("unexpected codex-relay config: %+v", got)
	}

	multi, ok, err := ReadRestrictedAssetRecovery(root, "codex-multi")
	if err != nil || !ok || multi.EffectiveMaxRetries() != 3 {
		t.Fatalf("codex-multi: cfg=%+v ok=%v err=%v", multi, ok, err)
	}

	if _, ok, err := ReadRestrictedAssetRecovery(root, "codex-off"); err != nil || ok {
		t.Fatalf("codex-off: ok=%v err=%v", ok, err)
	}
	if _, ok, err := ReadRestrictedAssetRecovery(root, "unconfigured"); err != nil || ok {
		t.Fatalf("unconfigured: ok=%v err=%v", ok, err)
	}

	cloned := got.Clone()
	cloned.ErrorPatterns[0] = "mutated"
	if got.ErrorPatterns[0] == "mutated" {
		t.Fatal("Clone shared ErrorPatterns backing array")
	}
}

func TestRestrictedAssetRecoveryRejectsInvalidConfiguration(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		json string
	}{
		{"enabled without error patterns", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true}}}`},
		{"negative max retries", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["409"],"max_retries":-1}}}`},
		{"max retries above cap", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["409"],"max_retries":4}}}`},
		{"empty error pattern", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["   "]}}}`},
		{"invalid error regex", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["[unclosed-secret-token"]}}}`},
		{"invalid entity regex", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["409"],"entity_patterns":["(unclosed-secret"]}}}`},
		{"unknown field", `{"codex-relay":{"restricted_asset_recovery":{"enabled":true,"error_patterns":["409"],"bogus":true}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, Filename), []byte(tc.json), 0o600); err != nil {
				t.Fatal(err)
			}
			_, ok, err := ReadRestrictedAssetRecovery(root, "codex-relay")
			if err == nil || ok {
				t.Fatalf("expected validation error, got ok=%v err=%v", ok, err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("validation error leaked raw pattern text: %v", err)
			}
		})
	}
}
