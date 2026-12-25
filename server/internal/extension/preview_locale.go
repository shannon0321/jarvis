package extension

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// In returns a presentation copy of a staged preview. Consent digests, manifests, staging data and
// the captured old manifest stay unchanged, so switching languages never changes what gets installed.
func (pv *Preview) In(l i18n.Lang) *Preview {
	return pv.ForClient(l, "")
}

// ForClient also translates ordinary status warnings when a client explicitly
// requests a language. Legacy clients only translate warnings on a rename.
func (pv *Preview) ForClient(l, requested i18n.Lang) *Preview {
	if pv == nil || l == "" {
		return pv
	}
	out := *pv
	if pv.Manifest != nil && pv.l10n != nil {
		// a copy of the manifest with the name and description in l (#897); the one approved is pv.Manifest's
		m := *pv.Manifest
		m.Name, m.Description = pv.l10n.Name(l, m.Name), pv.l10n.Description(l, m.Description)
		out.Manifest = &m
	}
	if pv.Manifest != nil {
		out.Permissions = ExplainWith(l, pv.Manifest, pv.config)
		if pv.previous != nil {
			out.AddedPermissions = AddedWith(l, pv.previous, pv.Manifest, pv.config)
		}
	}
	rename := pv.RenameFrom != "" && pv.Manifest != nil
	if rename || (requested != "" && pv.Manifest != nil) {
		out.Warnings = slices.Clone(pv.Warnings)
		for i, warning := range out.Warnings {
			out.Warnings[i] = i18n.ExtensionStatusText(requested.Or(l), warning)
		}
	}
	if rename {
		notice := i18n.T(requested.Or(l), "extension-identity.confirmation", i18n.Args{"from": pv.RenameFrom, "to": pv.Manifest.ID})
		if !slices.Contains(out.Warnings, notice) {
			out.Warnings = append([]string{notice}, out.Warnings...)
		}
	}
	if pv.Bundle != nil {
		out.Bundle = make([]*Preview, len(pv.Bundle))
		for i, child := range pv.Bundle {
			out.Bundle[i] = child.ForClient(l, requested)
		}
	}
	return &out
}
