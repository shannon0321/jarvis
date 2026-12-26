package manager

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/extmgr"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

type wiringWithUnconfiguredConnector struct{ *extmgr.Manager }

func (w wiringWithUnconfiguredConnector) WiringSources(ctx context.Context) ([]extwire.WiringSource, bool) {
	sources, ready := w.Manager.WiringSources(ctx)
	return append(sources, extwire.WiringSource{ID: "example", Kind: extwire.WiringConnector,
		Enabled: true, State: connector.StateNotConfigured}), ready
}

func TestWiringShowsDisabledMachineExtensions(t *testing.T) {
	ext := extmgr.New(extmgr.Options{Dir: t.TempDir(), Config: &extmgr.Config{}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := ext.Run(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { <-done })
	<-ext.Started()
	svc := assistant.New(assistant.Options{Hub: &readinessHub{}, Wiring: wiringWithUnconfiguredConnector{ext}, MachineControls: ext})
	svc.SetExtensions(ext)
	read := func(filter string) []assistantwire.WiringRow {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/wiring?section=tools&kind=main"+filter, nil)
		res := httptest.NewRecorder()
		svc.ServeHTTP(res, req)
		var out assistantwire.Wiring
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatalf("wiring %s: %d %s", filter, res.Code, res.Body)
		}
		return out.Tools.Roles[0].ServerSummaries
	}
	active, inactive := read(""), read("&status=inactive")
	for _, id := range []string{"cua", "ego", "android"} {
		matches := func(row assistantwire.WiringRow) bool { return row.ServerID == id }
		i := slices.IndexFunc(inactive, matches)
		if i < 0 || slices.ContainsFunc(active, matches) {
			t.Errorf("%s must appear only in the inactive list", id)
			continue
		}
		row := inactive[i]
		if row.Enabled || row.Partition != assistantwire.WiringInactive || row.State != "disabled" || row.Health != "disabled" || row.Coverage != "observed" {
			t.Errorf("unexpected inactive row: %+v, facts: %+v", row, row.WiringSourceFacts)
		}
		if row.RunOn != "computers" || !row.ConfigurableByMachine || len(row.Machines) != 0 {
			t.Errorf("unexpected machine placement: %+v", row.WiringSourceFacts)
		}
	}
	for _, rows := range [][]assistantwire.WiringRow{active, inactive} {
		if slices.ContainsFunc(rows, func(row assistantwire.WiringRow) bool { return row.ServerID == "example" }) {
			t.Error("an unconfigured connector was listed")
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/wiring/android", nil)
	req.Header.Set(assistantwire.RoleHeader, "full")
	res := httptest.NewRecorder()
	svc.ServeHTTP(res, req)
	var statuses assistantwire.WiringAndroidStatusResponse
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &statuses) != nil || statuses.SourceID != "s_YW5kcm9pZA" ||
		statuses.Machines == nil || len(statuses.Machines) != 0 || statuses.Statuses == nil || len(statuses.Statuses) != 0 {
		t.Fatalf("Android wiring for an unconfigured manager: %d %s", res.Code, res.Body)
	}
}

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
