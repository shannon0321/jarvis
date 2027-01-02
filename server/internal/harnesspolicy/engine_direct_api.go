package harnesspolicy

import "github.com/shannon0321/jarvis/server/internal/proto"

var targetDirectAPI = Engine{
	ID: DirectAPIHarnessID,
	Endpoint: EndpointSupport{
		DisplayName: "Direct API",
		Kind:        "direct_api",
		SupportedProtocols: []proto.ProtocolID{
			proto.ProtocolAnthropicMessages,
			proto.ProtocolOpenAIResponses,
			proto.ProtocolOpenAIChat,
			proto.ProtocolGoogleGenAI,
		},
		DefaultProtocol:        proto.ProtocolAnthropicMessages,
		AuthSchemes:            []proto.AuthScheme{proto.AuthBearer, proto.AuthAPIKey, proto.AuthAuto},
		DefaultAuth:            proto.AuthBearer,
		EffortVocab:            append([]string{"none"}, proto.EffortLevels...),
		SupportsCustomEndpoint: true,
		RequiresBaseURL:        true,
		SupportsCustomHeaders:  true,
		SupportsProxy:          false,
		SupportsCatalogOnly:    false,
		SupportsOwnService:     false,
		SupportsModelProbe:     true,
		SupportsCLIArgs:        false,
		DefaultOwnService:      proto.OwnServiceUse,
		OptionFields: []proto.OptionFieldSpec{
			{Key: "via_machine", Type: "string", Section: "advanced", Description: "Machine ID whose node relays direct API requests instead of the manager host."},
		},
	},
}
