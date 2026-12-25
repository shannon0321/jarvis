package nodeproto

// EffectGate: the node holds every Bash call of a session Persona started against the configured effect commands
// (proto.MethodEffectCommands) and runs one only when the manager allows it at that moment (proto.MethodEffectCheck).
// A node without it runs them by the usual permission flow; plan admission and the launch gate still hold.
const EffectGate = "effect_gate_v1"

func init() { Announced = append(Announced, EffectGate) }
