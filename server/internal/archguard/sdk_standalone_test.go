package archguard

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	repoPath = "github.com/shannon0321/jarvis"
	sdkPath  = repoPath + "/sdk/go"
	sdkDir   = serverDir + "/../sdk/go" // the SDK, from this package
)

// The SDK is what an extension may use of this repository, so it stands alone: none of its files, whatever their build
// constraints, imports anything of this repository but the SDK; the server builds it from sdk/go and with nothing else
// of this repository, as the go tool resolves it; and the server's go.mod takes only the SDK from a directory and no
// version of this repository's code under another path.
func TestTheSDKStandsAlone(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool:", err)
	}
	sdkReal := sdkRealPath(sdkDir)
	for file, imps := range sdkImportsUnder(t, sdkDir) {
		for _, p := range imps {
			if sdkWithin(p, repoPath) && !sdkWithin(p, sdkPath) {
				t.Errorf("%s imports %s: the SDK imports nothing of this repository but itself", file, p)
			}
		}
	}
	out, err := exec.Command(goBin, "list", "-deps", "-test", "-f", "{{.ImportPath}}\t{{.Dir}}", sdkPath+"/...").Output()
	if ee, ok := err.(*exec.ExitError); ok {
		t.Fatalf("go list: %v: %s", err, ee.Stderr)
	} else if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		raw, dir, _ := strings.Cut(line, "\t")
		// the package a go list entry is or tests: "…/x [….test]", …/x.test and …/x_test are …/x
		path, _, _ := strings.Cut(raw, " ")
		p := strings.TrimSuffix(strings.TrimSuffix(path, ".test"), "_test")
		if sdkWithin(p, repoPath) && (!sdkWithin(p, sdkPath) || dir != "" && !sdkInside(sdkRealPath(dir), sdkReal)) {
			t.Errorf("the server builds %s from %s: the SDK is sdk/go and depends on nothing else of this repository", p, dir)
		}
	}
	out, err = exec.Command(goBin, "mod", "edit", "-json", serverDir+"/go.mod").Output()
	if err != nil {
		t.Fatalf("go mod edit -json: %v", err)
	}
	var mod struct {
		Replace []struct {
			Old, New struct{ Path, Version string }
		}
	}
	if err := json.Unmarshal(out, &mod); err != nil {
		t.Fatal(err)
	}
	for _, r := range mod.Replace {
		if r.Old.Path == sdkPath && r.New.Path == "../sdk/go" && r.New.Version == "" {
			continue
		}
		if r.New.Version == "" || sdkWithin(r.New.Path, repoPath) || sdkWithin(r.Old.Path, sdkPath) {
			t.Errorf("go.mod replaces %s with %s %s: only the SDK comes from a directory, and this repository's code "+
				"only under its own path", r.Old.Path, r.New.Path, r.New.Version)
		}
	}
}

// sdkWithin says the import path p is path or a package under it.
func sdkWithin(p, path string) bool { return p == path || strings.HasPrefix(p, path+"/") }

// sdkInside says the location path is dir or under it.
func sdkInside(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// sdkRealPath is path's absolute location with links followed, or path itself when it cannot be resolved.
func sdkRealPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if loc, err := filepath.EvalSymlinks(path); err == nil {
		path = loc
	}
	return path
}

// sdkImportsUnder are the imports of every .go file under dir, by file: tests, testdata and every build constraint
// included. A file named with a leading . or _ is never built and is left out; a link is an error, since it could
// bring in code this guard does not read; a file that cannot be parsed (a template, a broken fixture) imports nothing.
func sdkImportsUnder(t *testing.T, dir string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.Type()&fs.ModeSymlink != 0:
			t.Errorf("%s is a symbolic link: the files this guard reads are its own", path)
		case d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_"):
		default:
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Logf("%s: %v (cannot be built, so it imports nothing)", path, err)
				return nil
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				out[path] = append(out[path], p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(fmt.Errorf("walk %s: %w", dir, err))
	}
	return out
}
