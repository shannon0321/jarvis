package resourcequeue

import (
	"errors"
	"testing"
)

func TestCheckDefinitions(t *testing.T) {
	t.Parallel()
	good := Definition{ID: "example-runner", Capacity: 2, Mirror: Mirror{Machine: "example-machine", Target: "runner@example.test", Port: 22},
		Repositories: map[string]string{"example": "git@example.test:example.git"}}
	if err := CheckDefinitions([]Definition{good, {ID: "other", Capacity: 64, Mirror: Mirror{Machine: "m", Target: "t"}}}); err != nil {
		t.Fatalf("valid registry refused: %v", err)
	}
	if err := CheckDefinitions(nil); err != nil {
		t.Fatalf("an empty registry: %v", err)
	}
	for name, edit := range map[string]func(*Definition){
		"id":            func(d *Definition) { d.ID = "-bad" },
		"dots":          func(d *Definition) { d.ID = "a/../b" },
		"capacity low":  func(d *Definition) { d.Capacity = 0 },
		"capacity high": func(d *Definition) { d.Capacity = 65 },
		"no machine":    func(d *Definition) { d.Mirror.Machine = "" },
		"no target":     func(d *Definition) { d.Mirror.Target = "" },
		"option target": func(d *Definition) { d.Mirror.Target = "-oProxyCommand=x" },
		"spaced target": func(d *Definition) { d.Mirror.Target = "a b" },
		"port":          func(d *Definition) { d.Mirror.Port = 70000 },
		"identity":      func(d *Definition) { d.Mirror.Identity = "key\nfile" },
		"repository":    func(d *Definition) { d.Repositories = map[string]string{"example": ""} },
	} {
		d := good
		d.Repositories = map[string]string{"example": "git@example.test:example.git"}
		edit(&d)
		if err := CheckDefinitions([]Definition{d}); !errors.Is(err, ErrInvalidDefinition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckDefinitions([]Definition{good, good}); !errors.Is(err, ErrInvalidDefinition) {
		t.Fatalf("a repeated id: %v", err)
	}
}
