package assistant

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// Storage tests use private SQLite files. Run with a throw-away HOME (testhome): nothing in the package may write
// the default ~/.persona. Every inbox
// list checks the item bytes GET /api/v1/inbox kept against a fresh encoding (inboxMemoVerify): a change of an item
// that forgets nothing (touched, chainAdd, saveInboxPrepared) fails the run.
//
// Retries that give a real model or hub time to recover wait a millisecond here: the fakes answer a retry as they
// answered the first try, so the real pause (three seconds for the done judge) only
// added about a minute and a half to the package's run (#7644). The tests of the retries themselves set their own.
func TestMain(m *testing.M) {
	taskDoneRetryAfter = time.Millisecond
	os.Exit(testhome.Main(func() int { return dbtest.Main(m) }))
}

// The package's tests never see the developer's HOME or PERSONA_HOME.
func TestTestsRunInAThrowAwayHome(t *testing.T) {
	if !testhome.Active() || os.Getenv("PERSONA_HOME") != "" {
		t.Fatalf("not isolated: active %v, PERSONA_HOME %q", testhome.Active(), os.Getenv("PERSONA_HOME"))
	}
}

// devices.New and extmgr.New run before svc, ext, and bh are assigned in run();
// passing a method value such as svc.blockingInteraction evaluates the nil receiver
// immediately and panics on the first callback invocation.
func TestRunCallbacksDoNotCaptureNilServiceMethodValues(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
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
		t.Fatalf("expected devices.Options and extmgr.Options literals in main.go, checked %d", checked)
	}
}
