package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestSettingsCollectionWritesStayFrozen checks direct Assistant writes of
// whole maps and slices to settings. Existing call sites are shrink-only.
func TestSettingsCollectionWritesStayFrozen(t *testing.T) {
	legacy := map[string]bool{
		"approval_detached.go detachedGrantSetting":           true,
		"conversation_space_backfill.go spaceBackfillGoneKey": true,
		"inbox/mutes.go inboxMutesKey":                        true,
		"inbox_forward.go inboxTodoForwardLedgerKey":          true,
		"model_candidates.go requestedKey(purpose)":           true,
		"model_pick.go modelPicksKey":                         true,
		"models/launcher_store.go HiddenLaunchersKey":         true,
		"models/launcher_store.go MachineKeysKey":             true,
		"models/launcher_store.go ManagedLaunchersKey":        true,
		"models_external.go launchersZshrcKey":                true,
		"models_launchers_push.go launchersMetaKey":           true,
		"resource_queue.go resourceDefinitionsKey":            true,
		"rollover/legacy_handoff.go deliverySettingKey":       true,
		"rollover/legacy_handoff.go seedSettingKey":           true,
		"schedule/briefing_receipt.go BriefFallbacksKey":      true,
		"schedule/schedule.go TasksKey":                       true,
		"supervise_dedup.go superviseDedupKey":                true,
		"supervision/wake_book.go b.Setting":                  true,
		"task_space.go taskSpacesKey":                         true,
		"tasks_sends_out.go sendsOutKey":                      true,
	}
	fset := token.NewFileSet()
	root := filepath.Join(serverDir, "internal", "assistant")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for node := range ast.Preorder(file) {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				continue
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || len(call.Args) < 2 {
				continue
			}
			check := func(key, value ast.Expr) {
				_, fixedLength := ast.Unparen(value).(*ast.CompositeLit)
				if fixedLength || !settingCollection(value) {
					return
				}
				site := strings.TrimPrefix(serverPath(path), "internal/assistant/") + " " + types.ExprString(key)
				if !legacy[site] {
					t.Errorf("%s: whole collection written to settings (%s); see AGENTS/04-database.md", pos(fset, call), site)
				}
			}
			switch method.Sel.Name {
			case "PutSetting", "PutSettingIfUnset", "CompareSetting":
				if len(call.Args) >= 3 {
					check(call.Args[1], call.Args[len(call.Args)-1])
				}
			case "PutSettings":
				if batch, ok := settingInitializer(call.Args[1]).(*ast.CompositeLit); ok {
					for _, item := range batch.Elts {
						if pair, ok := item.(*ast.KeyValueExpr); ok {
							check(pair.Key, pair.Value)
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// settingInitializer follows a local declaration to its value or explicit type.
func settingInitializer(expr ast.Expr) ast.Expr {
	name, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok || name.Obj == nil {
		return ast.Unparen(expr)
	}
	switch decl := name.Obj.Decl.(type) {
	case *ast.Field:
		return decl.Type
	case *ast.ValueSpec:
		if decl.Type != nil {
			return decl.Type
		}
		for i, id := range decl.Names {
			if id.Name == name.Name && i < len(decl.Values) {
				return settingInitializer(decl.Values[i])
			}
		}
	case *ast.AssignStmt:
		for i, lhs := range decl.Lhs {
			if id, ok := lhs.(*ast.Ident); ok && id.Name == name.Name && i < len(decl.Rhs) {
				return settingInitializer(decl.Rhs[i])
			}
		}
	}
	return name
}

func settingCollection(expr ast.Expr) bool {
	switch value := settingInitializer(expr).(type) {
	case *ast.CompositeLit:
		return settingCollection(value.Type)
	case *ast.MapType:
		return true
	case *ast.ArrayType:
		return value.Len == nil
	case *ast.CallExpr:
		switch types.ExprString(value.Fun) {
		case "append", "maps.Clone", "slices.Clone":
			return true
		case "make":
			return settingCollection(value.Args[0])
		}
	}
	return false
}
