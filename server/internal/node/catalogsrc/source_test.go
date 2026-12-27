package catalogsrc

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDeclaredExecCatalogColdAndRefresh(t *testing.T) {
	spec := modelcatalog.Builtin("agy").Spec
	cache := modelcatalog.NewCache("", time.Now, t.Logf)
	model := "example-initial"
	sourceCalls := 0
	reader := New(Dependencies{Exec: func(_ context.Context, argv []string) ([]byte, error) {
		if !slices.Equal(argv, []string{"models"}) {
			t.Errorf("wrong discovery command: %v", argv)
		}
		sourceCalls++
		return []byte(model + "\tExample model\n"), nil
	}})
	read := func(want string, refresh bool) {
		t.Helper()
		out, err := cache.Read(t.Context(), "agy", Fingerprint(spec, "", "", ""), refresh, time.Second,
			func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
				return reader.Read(ctx, spec, refresh)
			})
		if err != nil || len(out.Models) != 1 || out.Models[0].ID != want {
			t.Fatalf("refresh %t: %+v, %v; want %q", refresh, out, err, want)
		}
	}
	read(model, false)
	model = "example-updated"
	read("example-initial", false)
	read(model, true)
	if sourceCalls != 2 {
		t.Fatalf("catalog invoked its source %d times, want 2", sourceCalls)
	}
}
