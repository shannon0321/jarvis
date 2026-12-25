package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const assistantDir = serverDir + "/internal/assistant"

// Inbox and task state are private to their domains. Guard the actual declarations:
// a selector named book on an unrelated receiver says nothing about ownership.
func TestInboxBookStaysInTheInbox(t *testing.T) {
	fset := token.NewFileSet()
	for name, file := range assistantFiles(t, fset) {
		for _, declaration := range file.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok || group.Tok != token.TYPE {
				continue
			}
			for _, entry := range group.Specs {
				spec := entry.(*ast.TypeSpec)
				switch spec.Name.Name {
				case "inboxBook", "todoBook":
					t.Errorf("%s: keep the inventory private to its domain", pos(fset, spec))
				case "InboxItem", "Todo", "TodoAgent":
					if !spec.Assign.IsValid() {
						t.Errorf("%s: %s must use the canonical domain record", name, spec.Name.Name)
					}
				}
			}
		}
	}
}

// assistantFiles are internal/assistant's production files, parsed, by name.
func assistantFiles(t *testing.T, fset *token.FileSet) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(assistantDir, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no files in %s: %v", assistantDir, err)
	}
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(p)] = f
	}
	return files
}

const inboxScopesFile = "inbox_scopes.go"

// The Inbox registers its own tools and scopes. The central tables may not duplicate them.
func TestCentralListsGainNoInboxEntry(t *testing.T) {
	described, err := filepath.Glob(filepath.Join(serverDir, "internal", "prompts", "mcp", "inbox", "*.md"))
	if err != nil {
		t.Fatalf("list Inbox tool descriptions: %v", err)
	}
	for i, p := range described {
		described[i] = strings.TrimSuffix(filepath.Base(p), ".md")
	}
	fset := token.NewFileSet()
	for _, e := range stringListVar(t, fset, filepath.Join(assistantDir, "tools.go"), "toolNames") {
		name, _ := strconv.Unquote(e.Value)
		if strings.HasPrefix(name, "inbox_") || slices.Contains(described, name) {
			t.Errorf("%s: register %s with the Inbox tools", pos(fset, e), name)
		}
	}
	for _, kv := range mapVar(t, fset, filepath.Join(serverDir, "internal", "extwire", "scopes.go"), "RouteScopes") {
		route, inbox, ok := inboxRouteScope(kv)
		if !ok {
			t.Errorf("%s: a RouteScopes key that is no string literal: this guard reads only those", pos(fset, kv))
		} else if inbox {
			t.Errorf("%s: give the Inbox route %q its scope in extwire/%s", pos(fset, kv), route, inboxScopesFile)
		}
	}
	added := addedRouteScopes(t, fset)
	if len(added[inboxScopesFile]) == 0 {
		t.Errorf("extwire/%s gives no route a scope: this guard reads addRouteScopes(map[string]string{…}) calls",
			inboxScopesFile)
	}
	for _, file := range slices.Sorted(maps.Keys(added)) {
		for _, kv := range added[file] {
			route, inbox, ok := inboxRouteScope(kv)
			switch {
			case !ok:
				t.Errorf("%s: an addRouteScopes key that is no string literal: this guard reads only those", pos(fset, kv))
			case file == inboxScopesFile && !inbox:
				t.Errorf("%s: %q is no Inbox route: give it its scope in its own domain's file, extwire/<domain>_scopes.go",
					pos(fset, kv), route)
			case file != inboxScopesFile && inbox:
				t.Errorf("%s: the Inbox route %q gets its scope outside the Inbox's file: move it to extwire/%s",
					pos(fset, kv), route, inboxScopesFile)
			}
		}
	}
}

// inboxRouteScope reads one entry of a route scope table: its route, and whether that is an Inbox route (under
// /api/v1/inbox or /api/v1/translate, or needing an Inbox scope); ok is false for a key that is no string literal.
func inboxRouteScope(kv *ast.KeyValueExpr) (route string, inbox, ok bool) {
	key, isLit := kv.Key.(*ast.BasicLit)
	if !isLit || key.Kind != token.STRING {
		return "", false, false
	}
	route, _ = strconv.Unquote(key.Value)
	_, p, hasMethod := strings.Cut(route, " ")
	if !hasMethod {
		p = route
	}
	inbox = strings.HasPrefix(types.ExprString(kv.Value), "ScopeInbox")
	for _, under := range []string{"/api/v1/inbox", "/api/v1/translate"} {
		inbox = inbox || p == under || strings.HasPrefix(p, under+"/")
	}
	return route, inbox, true
}

// addedRouteScopes are the entries of every addRouteScopes(map[string]string{…}) call in internal/extwire's non-test
// files, by file name. An argument that is no map literal fails, since its entries cannot be read.
func addedRouteScopes(t *testing.T, fset *token.FileSet) map[string][]*ast.KeyValueExpr {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(serverDir, "internal", "extwire", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]*ast.KeyValueExpr{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if fn, ok := ast.Unparen(call.Fun).(*ast.Ident); !ok || fn.Name != "addRouteScopes" {
				return true
			}
			var lit *ast.CompositeLit
			if len(call.Args) == 1 {
				lit, _ = ast.Unparen(call.Args[0]).(*ast.CompositeLit)
			}
			if lit == nil {
				t.Errorf("%s: addRouteScopes takes no map literal: this guard reads only those", pos(fset, call))
				return true
			}
			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					out[filepath.Base(path)] = append(out[filepath.Base(path)], kv)
				}
			}
			return true
		})
	}
	return out
}

// stringListVar is the string literals of the package-level variable name in the file at path.
func stringListVar(t *testing.T, fset *token.FileSet, path, name string) []*ast.BasicLit {
	t.Helper()
	var out []*ast.BasicLit
	ast.Inspect(varValue(t, fset, path, name), func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			out = append(out, lit)
		}
		return true
	})
	return out
}

// mapVar is the entries of the map literal the package-level variable name in the file at path is set to.
func mapVar(t *testing.T, fset *token.FileSet, path, name string) []*ast.KeyValueExpr {
	t.Helper()
	lit, ok := varValue(t, fset, path, name).(*ast.CompositeLit)
	if !ok {
		t.Fatalf("%s: %s is no map literal", path, name)
	}
	var out []*ast.KeyValueExpr
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			out = append(out, kv)
		}
	}
	return out
}

// varValue is the expression the package-level variable name in the file at path is set to.
func varValue(t *testing.T, fset *token.FileSet, path, name string) ast.Expr {
	t.Helper()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
			for _, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				for i, n := range v.Names {
					if n.Name == name && i < len(v.Values) {
						return v.Values[i]
					}
				}
			}
		}
	}
	t.Fatalf("%s: no package-level var %s = …", path, name)
	return nil
}
