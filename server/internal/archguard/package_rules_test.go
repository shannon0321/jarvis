package archguard

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	packageBaseline = "package_rules_baseline.json"
	lowerBaseline   = "run UPDATE_GOLDEN=1 go test ./internal/archguard -run '^TestPackageRules$' from server"
)

type packageRules struct {
	Imports map[string]string `json:"imports,omitempty"`
}

// TestPackageRules reads source directly so build-tagged code and platform-specific
// files count even when the current go toolchain would exclude them. Package sizes are
// the fast gate's (scripts/ci/root_package_growth.py): only it can compare them with the
// integration base.
func TestPackageRules(t *testing.T) {
	data, err := os.ReadFile(packageBaseline)
	if err != nil {
		t.Fatal(err)
	}
	var baseline packageRules
	if err := json.Unmarshal(data, &baseline); err != nil {
		t.Fatal(err)
	}

	imports := scanDomainImports(t, "..")
	next := packageRules{Imports: map[string]string{}}
	for edge := range imports {
		if reason := baseline.Imports[edge]; strings.TrimSpace(reason) != "" {
			next.Imports[edge] = reason
		} else {
			t.Errorf("domain import %s crosses a package boundary; use a contract or inject the dependency", edge)
		}
	}
	if t.Failed() {
		return
	}
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(packageBaseline, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	for edge := range baseline.Imports {
		if _, stillUsed := next.Imports[edge]; !stillUsed {
			t.Errorf("obsolete import exception %s; %s", edge, lowerBaseline)
		}
	}
}

// scanDomainImports returns each "<domain package> -> <package>" import, test files included, that leaves the
// domain for its root or a sibling.
func scanDomainImports(t *testing.T, dir string) map[string]bool {
	t.Helper()
	imports := map[string]bool{}
	if err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			base := entry.Name()
			if name != "." && (base == "testdata" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(entry.Name(), "_") {
			return nil
		}
		pkg := path.Join("internal", path.Dir(name))
		if domainRoot(pkg) == "" {
			return nil
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			quoted, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if dep, ok := strings.CutPrefix(quoted, modulePath); ok && crossesDomain(pkg, dep) {
				imports[pkg+" -> "+dep] = true
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return imports
}

func domainRoot(pkg string) string {
	for _, root := range []string{"internal/assistant", "internal/node", "internal/hub", "internal/devices", "internal/extmgr"} {
		if strings.HasPrefix(pkg, root+"/") {
			return root
		}
	}
	return ""
}

func crossesDomain(pkg, dep string) bool {
	root := domainRoot(pkg)
	return dep == root || (under(dep, root) && !under(pkg, dep) && !under(dep, pkg))
}
