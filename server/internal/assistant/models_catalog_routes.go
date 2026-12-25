package assistant

import (
	_ "embed"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// POST /api/v1/launchers/catalog (#4975): the built-in catalog's metadata for model ids typed by hand, so a provider
// form can show a name, a context window and thinking levels without fetching the gateway's model list. It is the
// lookup discovery fills its models with (builtinModels.Enrich); nothing is fetched, stored or keyed.

//go:embed models_catalog.json
var modelCatalogJSON []byte

// builtinModels is the built-in model catalog (assistant/modelcatalog): what is known of the models gateways commonly
// serve to Claude Code. A model a gateway lists is filled in from it.
var builtinModels = modelcatalog.New(modelCatalogJSON)

func (s *Service) providerCatalogRoutes() {
	s.handle("POST /api/v1/launchers/catalog", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []string `json:"ids"`
		}
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, i18n.Err("assistant-models_catalog_routes.err_bad_request"))
			return
		}
		models, err := s.catalog.Lookup(in.IDs)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		apierr.WriteJSON(w, struct {
			Models []proto.ProviderModel `json:"models"`
		}{models})
	})
}
