package manager

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// devices.New and extmgr.New run before svc, ext, and bh are assigned in run();
// passing a method value such as svc.blockingInteraction evaluates the nil receiver
// immediately and panics on the first callback invocation.
func TestRunCallbacksDoNotCaptureNilServiceMethodValues(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "composition.go", nil, 0)
	if err != nil {
		t.Fatalf("parse composition.go: %v", err)
	}
	deferred := map[string]bool{"svc": true, "ext": true, "bh": true}
	checked := 0
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || sel.Sel.Name != "Options" || (pkg.Name != "devices" && pkg.Name != "extmgr") {
			return true
		}
		checked++
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			valSel, ok := kv.Value.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			recv, ok := valSel.X.(*ast.Ident)
			if ok && deferred[recv.Name] {
				t.Errorf("%s: %s.%s captures %s.%s as a method value before %s is initialized; wrap in a closure",
					fset.Position(kv.Pos()), pkg.Name, kv.Key, recv.Name, valSel.Sel.Name, recv.Name)
			}
		}
		return true
	})
	if checked < 2 {
		t.Fatalf("expected devices.Options and extmgr.Options literals in composition.go, checked %d", checked)
	}
}
