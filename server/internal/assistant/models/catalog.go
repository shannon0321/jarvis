package models

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ModelMetadata interface {
	Enrich(proto.ProviderModel) proto.ProviderModel
	Model(string) (proto.ProviderModel, bool)
}

const (
	catalogLookupMaxIDs   = 100
	catalogLookupMaxIDLen = 200 // bytes, after trimming
)

// Lookup answers each trimmed, nonempty id once, in request order, with what builtinModels.Enrich fills in for it; an id
// it fills nothing for is left out. The answer is never nil.
func (d *Domain) Lookup(ids []string) ([]proto.ProviderModel, error) {
	if len(ids) > catalogLookupMaxIDs {
		return nil, i18n.Err("assistant-models_catalog_routes.err_too_many", i18n.Args{"max": catalogLookupMaxIDs})
	}
	out := []proto.ProviderModel{}
	seen := map[string]bool{}
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if len(id) > catalogLookupMaxIDLen {
			return nil, i18n.Err("assistant-models_catalog_routes.err_id_too_long", i18n.Args{"max": catalogLookupMaxIDLen})
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		m := d.metadata.Enrich(proto.ProviderModel{ID: id})
		if m.Name == "" && m.ContextWindow == 0 && len(m.Efforts) == 0 && m.DefaultEffort == "" {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}
