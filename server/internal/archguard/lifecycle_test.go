package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResidentHandoverHasOneEntryPoint(t *testing.T) {
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, root := range []string{"../node", "../nodecmd", "../nodeupdate"} {
		if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || !strings.HasSuffix(path, ".go") {
				return err
			}
			if strings.Contains(path, string(filepath.Separator)+"testdata"+string(filepath.Separator)) {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					selector, ok := call.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					id, _ := selector.X.(*ast.Ident)
					var authorized bool
					switch {
					case selector.Sel.Name == "PrepareExec":
						authorized = file.Name.Name == "nodecmd" && slices.Contains([]string{"runResident", "prepareResidentRecovery"}, fn.Name.Name)
					case id != nil && id.Name == "nodeupdate" && selector.Sel.Name == "Restart":
						authorized = file.Name.Name == "nodecmd" && fn.Name.Name == "runResident"
					case id != nil && id.Name == "signal" && selector.Sel.Name == "Notify" && len(call.Args) > 1 && isHangup(call.Args[1]):
						authorized = file.Name.Name == "nodecmd" && fn.Name.Name == "runResident"
					default:
						return true
					}
					seen[selector.Sel.Name] = true
					if !authorized {
						t.Errorf("%s: resident replacement must go through the coordinator", fset.Position(call.Pos()))
					}
					return true
				})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"PrepareExec", "Restart", "Notify"} {
		if !seen[name] {
			t.Errorf("resident coordinator entry %s was not found", name)
		}
	}
}

func isHangup(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "SIGHUP"
}

func TestLifecycleStateTransactionsAreLocal(t *testing.T) {
	fset := token.NewFileSet()
	for path, names := range map[string][]string{
		"../node/reload/admission.go":   {"Enter", "EnterHeadless", "SetHeadlessPaused", "SetGrace", "Resume", "commitPause"},
		"../node/reload/connections.go": {"SetPeer", "peersSnapshot"},
	} {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !slices.Contains(names, fn.Name.Name) {
				continue
			}
			checked++
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch expr := n.(type) {
				case *ast.UnaryExpr:
					if expr.Op == token.ARROW {
						t.Errorf("%s: lifecycle state transaction receives from a channel", fset.Position(expr.Pos()))
					}
				case *ast.GoStmt, *ast.SendStmt:
					t.Errorf("%s: lifecycle state transaction performs concurrency operations", fset.Position(n.Pos()))
				case *ast.CallExpr:
					switch call := expr.Fun.(type) {
					case *ast.SelectorExpr:
						if slices.Contains([]string{"Lock", "Unlock"}, call.Sel.Name) {
							return true
						}
					case *ast.Ident:
						if slices.Contains([]string{"append", "close", "delete", "len", "make"}, call.Name) {
							return true
						}
					}
					t.Errorf("%s: lifecycle state transaction calls outside local state", fset.Position(n.Pos()))
				}
				return true
			})
		}
		if checked != len(names) {
			t.Errorf("%s: checked %d lifecycle methods, expected %d", path, checked, len(names))
		}
	}
}

func TestAdaptersDependOnContractsAndPlatform(t *testing.T) {
	roots := []string{
		"internal/node/harness/agy", "internal/node/harness/agy/agyruntime",
		"internal/node/harness/claude", "internal/node/harness/claude/peer", "internal/node/harness/claude/profile", "internal/node/harness/claude/terminal",
		"internal/node/harness/codex", "internal/node/harness/codex/appserver/external", "internal/node/harness/codex/desktop",
		"internal/node/harness/codex/profile", "internal/node/harness/codex/terminal",
	}
	deps := packageDeps(t, roots...)
	controllers := slices.Concat(hubPart, managerPart)
	for _, root := range roots {
		for _, dep := range deps[importPath(root)] {
			rel, ok := strings.CutPrefix(dep, modulePath)
			if ok && (rel == "internal/node" || under(rel, "internal/nodecmd") ||
				slices.ContainsFunc(controllers, func(p string) bool { return under(rel, p) })) {
				t.Errorf("%s depends on controller package %s", root, rel)
			}
		}
	}
}
