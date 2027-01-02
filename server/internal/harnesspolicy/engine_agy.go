package harnesspolicy

import "github.com/shannon0321/jarvis/server/internal/proto"

var engineAgy = Engine{
	ID:            "agy",
	Family:        FamilyACP,
	ModelSwitch:   proto.ModelSwitchPolicyNextTurn,
	SendWhileBusy: proto.SendWhileBusyNativeQueue,
	Permissions:   Agy,
	Lifecycle:     Lifecycle{FinishSignal: "end_turn"},
	Harness: Harness{
		ResumableSources:      []string{""},
		InlineFirstPrompt:     true,
		EffortDisplayOnly:     true,
		LauncherSendWhileBusy: proto.SendWhileBusyNativeQueue,
		MidTurnInput:          true,
	},
	Endpoint: EndpointSupport{
		DisplayName:            "Antigravity",
		Kind:                   "cli",
		SupportedProtocols:     []proto.ProtocolID{proto.ProtocolOpenAIChat, proto.ProtocolGoogleGenAI},
		DefaultProtocol:        proto.ProtocolOpenAIChat,
		AuthSchemes:            []proto.AuthScheme{proto.AuthBearer, proto.AuthAPIKey},
		DefaultAuth:            proto.AuthBearer,
		SupportsCustomEndpoint: true,
		RequiresBaseURL:        false,
		SupportsCustomHeaders:  true,
		SupportsProxy:          true,
		SupportsCatalogOnly:    false,
		SupportsOwnService:     false,
		SupportsModelProbe:     true,
		SupportsCLIArgs:        true,
		DefaultOwnService:      proto.OwnServiceUse,
		URLHintKey:             "settings-providerwizard.url_agy_hint",
		ProtocolForURL: func(baseURL string) proto.ProtocolID {
			if isGoogleAIHost(baseURL) {
				return proto.ProtocolGoogleGenAI
			}
			return proto.ProtocolOpenAIChat
		},
		OptionFields: []proto.OptionFieldSpec{
			{Key: "gateway_mode", Type: "enum", Enum: []string{"gateway", "direct_byok"}, Default: "gateway", Section: "advanced", Description: "Native AGY_LLM_GATEWAY_* mode (default, supports openai_chat and google_genai) or direct developer API BYOK (google_genai only)."},
			{Key: "tier_pro", Type: "string", Section: "tiers", Description: "Model ID mapped to AGY_LLM_GATEWAY_TIER_PRO."},
			{Key: "tier_flash", Type: "string", Section: "tiers", Description: "Model ID mapped to AGY_LLM_GATEWAY_TIER_FLASH."},
			{Key: "tier_flash_lite", Type: "string", Section: "tiers", Description: "Model ID mapped to AGY_LLM_GATEWAY_TIER_FLASH_LITE."},
		},
	},
}
