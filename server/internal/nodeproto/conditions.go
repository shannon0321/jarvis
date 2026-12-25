package nodeproto

const Conditions = "conditions_v1"

// ConditionArgs: the node appends a command probe's per-watch arguments (proto.ConditionProbe.Args) to its configured
// command. A node without it ignores them, so the manager sends them only to a node that announces it.
const ConditionArgs = "condition_args_v1"

func init() { Announced = append(Announced, Conditions, ConditionArgs) }
