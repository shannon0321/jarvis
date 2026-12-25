package assistant

import (
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/bodyjson"
)

var (
	decodeBody      = bodyjson.Decode
	decodeLargeBody = bodyjson.DecodeLarge
	newRelayedBody  = bodyjson.Relayed
	writeBodyErr    = apierr.WriteBodyError
)
