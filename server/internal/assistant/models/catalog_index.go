package models

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CatalogIndex records every selectable spelling and its resolved model.
func CatalogIndex(res proto.LauncherModels) (map[string]bool, []string, map[string]string, string) {
	set := map[string]bool{}
	declared := make([]string, 0, len(res.Models)*2)
	aliases := map[string]string{}
	defaultModel := ""
	for _, x := range res.Models {
		set[x.ID] = true
		declared = append(declared, x.ID)
		if x.Family != "" {
			set[x.Family] = true
		}
		if x.Resolved != "" {
			set[x.Resolved] = true
			declared = append(declared, x.Resolved)
			aliases[x.ID] = x.Resolved
		}
		// a folded row's other spellings (oneRowPerModel) stand for the model it runs
		for _, a := range x.Aliases {
			set[a] = true
			declared = append(declared, a)
			if a != cmp.Or(x.Resolved, x.ID) {
				aliases[a] = cmp.Or(x.Resolved, x.ID)
			}
		}
		if x.Default && defaultModel == "" {
			defaultModel = x.ID
			if x.Resolved != "" {
				defaultModel = x.Resolved
			}
		}
	}
	return set, declared, aliases, defaultModel
}
