package nodeproto

const TurnModel = "turn_model_v1"

func init() { Announced = append(Announced, TurnModel) }

// ContextPolicy advertises pinned context policy bindings on managed sessions.
const ContextPolicy = "context_policy_v1"

func init() { Announced = append(Announced, ContextPolicy) }
