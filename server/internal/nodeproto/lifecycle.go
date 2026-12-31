package nodeproto

const Lifecycle = "agent_lifecycle_v1"
const LifecycleRead = "lifecycle.read"

const TurnReceipts = "turn_receipts_v1"

func init() { Announced = append(Announced, Lifecycle, TurnReceipts) }
