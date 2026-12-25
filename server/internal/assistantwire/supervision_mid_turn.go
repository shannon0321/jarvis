package assistantwire

// SupervisionMidTurnParam is the assistant.send parameter by which the manager lets a supervision message that carries a
// completion report into the main conversation's running turn (nodeproto.SupervisionMidTurn). The node takes it there
// only where the conversation's agent takes input mid-turn natively; anywhere else, and without the parameter, a busy
// conversation refuses the message (CodeConversationBusy) and the manager delivers it once the turn ends.
const SupervisionMidTurnParam = "supervision_mid_turn"
