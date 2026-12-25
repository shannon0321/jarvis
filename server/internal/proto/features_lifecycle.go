package proto

const (
	FeatureConnectionApproval = "connection_approval_v1"
	ConnectionHeader          = "X-Persona-Connection-Approval"
	ConnectionTool            = "connection_approval"
)

func init() { Features = append(Features, FeatureConnectionApproval) }

const FeatureAgentLifecycle = "agent_lifecycle_v1"

// FeatureScopedDeviceMint advertises minting decision and adapter grants from Settings.
const FeatureScopedDeviceMint = "scoped_device_mint_v1"

func init() { Features = append(Features, FeatureScopedDeviceMint, FeatureAgentLifecycle) }
