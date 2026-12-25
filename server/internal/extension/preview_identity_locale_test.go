package extension

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func TestPreviewWarningsRespectDeclaredLanguage(t *testing.T) {
	child := &Preview{Manifest: &Manifest{ID: "example"}, Warnings: []string{"not answering"}}
	pv := &Preview{Bundle: []*Preview{child}}
	got := pv.ForClient(i18n.En, i18n.ZhHans)
	if got.Bundle[0].Warnings[0] != i18n.T(i18n.ZhHans, "extension-status.not_answering") {
		t.Fatalf("bundle warning: %v", got.Bundle[0].Warnings)
	}
	if child.Warnings[0] != "not answering" || pv.In(i18n.ZhHans).Bundle[0].Warnings[0] != "not answering" {
		t.Fatal("changed a staged or legacy warning")
	}
}

func TestIdentityPreviewPresentationDisclosesRenameToExistingClients(t *testing.T) {
	pv := &Preview{RenameFrom: "old-name", Manifest: &Manifest{ID: "new-name", Name: "Author name", Version: "2.0.0"},
		Warnings: []string{"Author diagnostic"}, Digest: "unchanged-consent"}
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		out := pv.In(lang)
		want := i18n.T(lang, "extension-identity.confirmation", i18n.Args{"from": "old-name", "to": "new-name"})
		if len(out.Warnings) != 2 || out.Warnings[0] != want || out.Warnings[1] != "Author diagnostic" {
			t.Fatalf("localized identity warning %s: %+v", lang, out.Warnings)
		}
		if len(out.In(lang).Warnings) != 2 || out.Digest != pv.Digest || out.Manifest != pv.Manifest {
			t.Fatal("presentation duplicated warnings or changed consent")
		}
	}
	if len(pv.Warnings) != 1 || pv.Warnings[0] != "Author diagnostic" {
		t.Fatal("presentation mutated the staged preview")
	}
}
