package profile

import (
	"testing"
)

func TestCodexSourceOverrideReplacesInlineTables(t *testing.T) {
	config := map[string]any{}
	for _, override := range []string{`model_providers."provider.name"={base_url="https://gw.example.com",http_headers={"X-Team"="blue"}}`, `model_providers."provider.name".http_headers={}`} {
		if err := setSourceOverride(config, override); err != nil {
			t.Fatal(err)
		}
	}
	provider := config["model_providers"].(map[string]any)["provider.name"].(map[string]any)
	if len(provider["http_headers"].(map[string]any)) != 0 || provider["base_url"] != "https://gw.example.com" {
		t.Fatal("inline override did not replace the selected leaf")
	}
}
