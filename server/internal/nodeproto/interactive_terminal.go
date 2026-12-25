package nodeproto

// InteractiveTerminalKeys binds screen-card input to one run of a temporary terminal.
const InteractiveTerminalKeys = "interactive_terminal_keys_v1"

const InteractiveTerminalControl = "interactive_terminal_control_v1"

func init() { Announced = append(Announced, InteractiveTerminalKeys, InteractiveTerminalControl) }
