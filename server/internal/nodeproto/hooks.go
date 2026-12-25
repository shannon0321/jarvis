package nodeproto

// HooksV2: the node's hooks know a rule's mode (hookwire.ModeObserve), so its manager may send it observe rules.
const HooksV2 = "node_hooks_v2"

func init() { Announced = append(Announced, HooksV2) }
