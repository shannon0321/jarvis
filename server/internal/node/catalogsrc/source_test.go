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
	reader := New(Dependencies{Exec: func(_ context.Context, argv, unsetEnv []string) ([]byte, error) {
		if !slices.Equal(argv, []string{"models"}) {
			t.Errorf("wrong discovery command: %v", argv)
		}
		if !slices.Equal(unsetEnv, []string{"AGY_ENABLE_HUB"}) {
			t.Errorf("wrong unset_env: %v", unsetEnv)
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

func TestDeclaredExecDefaultFromAndEmptyFallback(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	spec := modelcatalog.CatalogSpec{
		Source: modelcatalog.Source{
			Kind:        "exec",
			Argv:        []string{"models"},
			Parser:      "tsv",
			DefaultFrom: settings,
			UnsetEnv:    []string{"AGY_ENABLE_HUB"},
		},
		FallbackSource: &modelcatalog.Source{Kind: "protocol"},
	}
	if err := os.WriteFile(settings, append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"model":"model-b"}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(100, 0)
	if err := os.Chtimes(settings, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	firstFP := Fingerprint(spec, "", "", "")

	execOutput := "Fetching available models...\nmodel-a\tModel A\nmodel-b\tModel B\n"
	var fallbackCalls int
	var fallbackErr error
	reader := New(Dependencies{
		Exec: func(_ context.Context, _, _ []string) ([]byte, error) {
			return []byte(execOutput), nil
		},
		Protocol: func(_ context.Context, _ bool) (proto.LauncherModels, error) {
			fallbackCalls++
			if fallbackErr != nil {
				return proto.LauncherModels{}, fallbackErr
			}
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "proto-1", Default: true}}}, nil
		},
	})
	out, err := reader.Read(t.Context(), spec, false)
	if err != nil || len(out.Models) != 2 || out.Models[0].Default || !out.Models[1].Default {
		t.Fatalf("BOM default_from: %+v, %v", out.Models, err)
	}

	// Updating DefaultFrom changes Fingerprint and selects the new default; missing DefaultFrom falls back to first row.
	if err := os.WriteFile(settings, []byte(`{"model":"model-a"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(settings, stamp.Add(time.Second), stamp.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if Fingerprint(spec, "", "", "") == firstFP {
		t.Fatal("updating exec default_from did not change fingerprint")
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	out, err = reader.Read(t.Context(), spec, false)
	if err != nil || len(out.Models) != 2 || !out.Models[0].Default || out.Models[1].Default {
		t.Fatalf("missing default_from should default to first row: %+v, %v", out.Models, err)
	}

	// Exec exiting 0 with no parsed rows falls back to FallbackSource.
	execOutput = "Fetching available models...\n"
	out, err = reader.Read(t.Context(), spec, true)
	if err != nil || fallbackCalls != 1 || len(out.Models) != 1 || out.Models[0].ID != "proto-1" {
		t.Fatalf("empty exec output should fall back to protocol: %+v, %v (calls=%d)", out.Models, err, fallbackCalls)
	}

	// When both empty exec output and fallback fail, return the error instead of an empty 200.
	fallbackErr = errors.New("protocol unavailable")
	if _, err := reader.Read(t.Context(), spec, true); !errors.Is(err, fallbackErr) {
		t.Fatalf("empty exec + failed fallback = %v, want %v", err, fallbackErr)
	}
}
