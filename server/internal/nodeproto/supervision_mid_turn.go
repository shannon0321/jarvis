package nodeproto

// SupervisionMidTurn: the node reads assistant.send's supervision_mid_turn (assistantwire.SupervisionMidTurnParam) and
// puts such a supervision message into a running turn of an agent that takes input mid-turn natively (Codex turn/steer,
// Antigravity's concurrent prompt). A node without it refuses every supervision message while the turn runs.
const SupervisionMidTurn = "supervision_mid_turn_v1"

func init() { Announced = append(Announced, SupervisionMidTurn) }
