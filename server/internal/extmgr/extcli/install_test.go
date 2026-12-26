package extcli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The install preview: what the command words itself is in the terminal's language, around the permission lines the
// hub wrote in that language.
func TestPrintPreviewInTheTerminalLanguage(t *testing.T) {
	pv := &extension.Preview{
		Manifest:        &extension.Manifest{ID: "example-notes", Name: "Notes", Version: "1.0.0", Publisher: "Example"},
		Permissions:     []extension.PermissionLine{{Title: "Run a program on the hub machine", Detail: "bin/notes"}},
		Warnings:        []string{"unsigned package"},
		MorePermissions: true,
	}
	var b strings.Builder
	printPreview(i18n.En, &b, pv)
	want := "Install example-notes 1.0.0 (Notes)\nPublisher: Example\nIt can:\n  · Run a program on the hub machine: bin/notes\n" +
		"The new version asks for more permissions than the current one.\nNote: unsigned package\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}

	var out bytes.Buffer
	if confirm(i18n.ZhHans, strings.NewReader("n\n"), &out) || out.String() != "继续吗？ [y/N] " {
		t.Fatalf("confirm: %q", out.String())
	}
	out.Reset()
	if !confirm(i18n.En, strings.NewReader("YES\n"), &out) || out.String() != "Continue? [y/N] " {
		t.Fatalf("confirm: %q", out.String())
	}
}
