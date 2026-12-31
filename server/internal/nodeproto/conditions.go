package nodeproto

const Conditions = "conditions_v1"

// ConditionArgs: the node appends a command probe's per-watch arguments (proto.ConditionProbe.Args) to its configured
// command. A node without it ignores them, so the manager sends them only to a node that announces it.
const ConditionArgs = "condition_args_v1"

// ConditionProbeCaps is announced statically by nodes that dynamically report configured optional probe capabilities
// such as ConditionDeliveryLink in their handshake. When a node announces ConditionProbeCaps, the absence of
// ConditionDeliveryLink authoritatively means delivery_link is not configured on that node.
const ConditionProbeCaps = "condition_probe_caps_v1"

// DeliveryLinkCommand is the PERSONA_WATCH_COMMANDS entry name for delivery pull/merge request probes.
const DeliveryLinkCommand = "delivery_link"

// ConditionDeliveryLink is announced dynamically by a node only when PERSONA_WATCH_COMMANDS defines a valid
// absolute-path DeliveryLinkCommand. Kept out of Announced so unconfigured nodes never attract doomed probes.
const ConditionDeliveryLink = "condition_delivery_link_v1"

// CodeProbeNotConfigured is the RPC error code returned by condition.probe when a command is not configured on the node.
const CodeProbeNotConfigured = "probe_not_configured"

func init() { Announced = append(Announced, Conditions, ConditionArgs, ConditionProbeCaps) }
