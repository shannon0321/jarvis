// Package speed maps Persona start choices to the service tiers advertised by App-Server.
package speed

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func Tier(speed string) string {
	switch speed {
	case "standard":
		return "default"
	case "fast":
		return "priority"
	case "ultrafast":
		return "ultrafast"
	default:
		return ""
	}
}

func Offered(tiers []proto.ServiceTier, tier string) bool {
	return len(tiers) > 0 && (tier == "default" || slices.ContainsFunc(tiers, func(t proto.ServiceTier) bool { return t.ID == tier }))
}

func Catalog(_ context.Context, catalog proto.LauncherModels) (proto.LauncherModels, error) {
	catalog.Models = slices.Clone(catalog.Models)
	for i := range catalog.Models {
		row := &catalog.Models[i]
		row.Speeds = nil
		for _, choice := range proto.Speeds {
			if Offered(row.ServiceTiers, Tier(choice)) {
				row.Speeds = append(row.Speeds, choice)
			}
		}
	}
	return catalog, nil
}
