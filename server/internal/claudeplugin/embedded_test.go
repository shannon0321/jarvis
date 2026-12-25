package claudeplugin

import (
	"path/filepath"
	"testing"
)

// The plugin a build carries is plugin/ as committed: the plugin persona listed from its own folder, without its
// tests.
func TestEmbeddedPluginIsTheRepositorysOne(t *testing.T) {
	b, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if b.ID() != "persona@persona" || b.Version == "" {
		t.Fatalf("embedded %s %q", b.ID(), b.Version)
	}
	src, err := BundleFromDir(pluginRoot)
	if err != nil {
		t.Fatal(err)
	}
	if src.Version != b.Version {
		t.Fatalf("embedded %s, plugin/ %s", b.Version, src.Version)
	}
	for _, f := range b.Files {
		if filepath.Dir(f.Path) == "tests" {
			t.Fatalf("test file carried: %s", f.Path)
		}
	}
	if _, ok := b.marketFiles()[".claude-plugin/marketplace.json"]; !ok {
		t.Fatal("no marketplace file")
	}
}
