package devices

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func sourcePermissionParams(ctx context.Context, params json.RawMessage, supported bool) (json.RawMessage, bool, error) {
	p := devicewire.SourcePermissionFrom(ctx)
	if !supported {
		p = proto.SourcePermission{}
	}
	out, err := inputdelivery.RewriteSourcePermission(params, p)
	return out, p.Valid(), err
}
