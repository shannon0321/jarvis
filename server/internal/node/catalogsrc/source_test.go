package catalogsrc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	var sourceCalls, protocolCalls int
	var execFailed bool
	reader := New(Dependencies{Exec: func(_ context.Context, argv []string) ([]byte, error) {
		if !slices.Equal(argv, []string{"models"}) {
			t.Errorf("wrong discovery command: %v", argv)
		}
		sourceCalls++
		if execFailed {
			return nil, errors.New("command unavailable")
		}
		return []byte(model + "\tExample model\n"), nil
	}, Protocol: func(_ context.Context, refresh bool) (proto.LauncherModels, error) {
		protocolCalls++
		if !refresh {
			t.Error("protocol did not receive the refresh request")
		}
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "protocol-model", Default: true}}}, nil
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
	if sourceCalls != 2 || protocolCalls != 0 {
		t.Fatalf("healthy discovery ran exec %d times and protocol %d times", sourceCalls, protocolCalls)
	}
	execFailed = true
	read("protocol-model", true)
	if sourceCalls != 3 || protocolCalls != 1 {
		t.Fatalf("failed discovery ran exec %d times and protocol %d times", sourceCalls, protocolCalls)
	}
}

func TestFingerprintFollowsWatchedSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "current.json")
	stamp := time.Unix(100, 0)
	linkTo := func(name string) {
		t.Helper()
		target := filepath.Join(dir, name)
		if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(target, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	spec := modelcatalog.CatalogSpec{WatchFiles: []string{link}}
	linkTo("first.json")
	first := Fingerprint(spec, "", "", "")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	linkTo("second.json")
	if next := Fingerprint(spec, "", "", ""); next == first {
		t.Fatal("changing a watched symlink target kept the same fingerprint")
	}
}
