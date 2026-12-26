package extcli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extension/sourcevalidate"
)

// requireSourceBuildBun is the bun that builds extension sources and fixtures; a test that needs one skips without it.
func requireSourceBuildBun(t *testing.T) string {
	t.Helper()
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun not in PATH")
	}
	return bun
}

func TestSourceNewBuildAndPackage(t *testing.T) {
	requireSourceBuildBun(t)
	dir := t.TempDir()
	if err := newExtension("example", "deno", "Example", dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	p, err := openProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.kind != "deno" {
		t.Fatal(p.kind)
	}
	if err := p.buildSource(context.Background(), io.Discard); err != nil {
		if errors.Is(err, sourcevalidate.ErrUnavailable) {
			t.Skip("UNAVAILABLE: independent source-validator resource gate; build acceptance not claimed")
		}
		t.Fatal(err)
	}
	if _, err := extension.CheckSourceBundle(dir, p.manifest.Runtime.Source); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.check(); err != nil {
		t.Fatal(err)
	}
	archive, err := p.tarball([]string{"linux-amd64"})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	bundled := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(h.Name) == "main.mjs" {
			bundled = true
		}
		if filepath.Ext(h.Name) == ".ts" || filepath.Ext(h.Name) == ".tsx" {
			t.Fatal("source entered package", h.Name)
		}
	}
	if !bundled {
		t.Fatal("package omitted bundle")
	}
	if err := testExtension(context.Background(), dir, io.Discard, io.Discard); err == nil {
		t.Fatal("CLI counted unsandboxed engine as acceptance")
	}
}
func TestSourceBuildRejectsOutputLinksBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "bundle")); err != nil {
		t.Fatal(err)
	}
	if err := makeSourceOutputDir(dir, "bundle/subdir"); err == nil {
		t.Fatal("accepted output symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "subdir")); !os.IsNotExist(err) {
		t.Fatal("created outside output before rejecting symlink")
	}
}
func TestSourceBuildAllowsSymlinkedProjectRoot(t *testing.T) {
	requireSourceBuildBun(t)
	dir := t.TempDir()
	if err := newExtension("example", "deno", "Example", dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	p, err := openProject(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.buildSource(context.Background(), io.Discard); err != nil {
		if errors.Is(err, sourcevalidate.ErrUnavailable) {
			t.Skip("UNAVAILABLE: independent source-validator resource gate; build acceptance not claimed")
		}
		t.Fatal(err)
	}
	if _, err := extension.CheckSourceBundle(link, p.manifest.Runtime.Source); err != nil {
		t.Fatal(err)
	}
}

func TestSourcePackBuildsOneArtifactForAllPlatforms(t *testing.T) {
	bun := requireSourceBuildBun(t)
	dir := t.TempDir()
	if err := newExtension("example", "deno", "Example", dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	calls := filepath.Join(shim, "calls")
	// Record invocations while preserving the real bundler and all its arguments.
	script := "#!/bin/sh\nprintf 'build\\n' >> \"$SOURCE_BUILD_CALLS\"\nexec \"$SOURCE_BUILD_BUN\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "bun"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SOURCE_BUILD_CALLS", calls)
	t.Setenv("SOURCE_BUILD_BUN", bun)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := packExtension(context.Background(), dir, map[string]string{}, io.Discard, io.Discard); err != nil {
		if errors.Is(err, sourcevalidate.ErrUnavailable) {
			t.Skip("UNAVAILABLE: independent source-validator resource gate; multi-platform build acceptance not claimed")
		}
		t.Fatal(err)
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "build\n" {
		t.Fatalf("platform-independent artifact was built repeatedly: %q", data)
	}
}
