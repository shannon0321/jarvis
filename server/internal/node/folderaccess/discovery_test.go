package folderaccess

import (
	"path/filepath"
	"testing"
)

func TestDiscoveryDoesNotEnterAnUnselectedProtectedFolder(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	d := NewDiscovery(home)
	for _, dir := range []string{"Desktop", "Documents", "Downloads", "Music", "Pictures", "Movies", "Library"} {
		protected := filepath.Join(home, dir)
		if d.Allows(home, filepath.Join(protected, "example")) {
			t.Errorf("discovery under home entered %s", dir)
		}
		if dir != "Library" && !d.Allows(protected, filepath.Join(protected, "example")) {
			t.Errorf("explicit selection of %s could not list its children", dir)
		}
	}
	if d.Allows(home, filepath.Join(home, "mUsIc", ".git")) ||
		!d.Allows(home, filepath.Join(home, "Music projects")) ||
		d.Allows(filepath.Join(home, "Library"), filepath.Join(home, "Library", "Mail")) ||
		!d.Allows(filepath.Join(home, "Library", "Mail"), filepath.Join(home, "Library")) ||
		d.CanGitWalk(home) || !d.CanGitWalk(filepath.Join(home, "project")) {
		t.Fatal("discovery scope crossed a protected folder boundary")
	}
}
