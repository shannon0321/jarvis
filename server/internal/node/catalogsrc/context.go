package catalogsrc

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// contextCapabilities overlays exact native model declarations, then checks
// their evidence against the resolved launcher binary.
func (r Reader) contextCapabilities(ctx context.Context, catalog *proto.LauncherModels, declarations map[string]proto.ModelContextCapability) {
	var version string
	probed := false
	for i := range catalog.Models {
		row := &catalog.Models[i]
		cap := row.ContextCapability
		if declaration, ok := declarations[row.Resolved]; ok {
			cap = &declaration
		}
		if declaration, ok := declarations[row.ID]; ok {
			cap = &declaration
		}
		if cap == nil {
			continue
		}
		value := *cap
		if r.deps.SupportsContext != nil && !r.deps.SupportsContext(value) {
			value.Evidence, value.Reason = "", contextpolicy.Unsupported
			row.ContextCapability = &value
			continue
		}
		if value.Version != "" && !probed {
			probed = true
			if r.deps.Exec != nil {
				raw, err := r.deps.Exec(ctx, []string{"--version"}, nil)
				if err == nil {
					for _, field := range strings.Fields(string(raw)) {
						field = strings.TrimPrefix(field, "v")
						if field != "" && field[0] >= '0' && field[0] <= '9' && strings.Count(field, ".") >= 2 {
							version = field
							break
						}
					}
				}
			}
		}
		if value.Version != "" && version != value.Version {
			value.Evidence, value.Reason = "", "launcher_version_unverified"
		}
		row.ContextCapability = &value
	}
}
