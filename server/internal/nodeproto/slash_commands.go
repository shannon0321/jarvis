package nodeproto

const SlashCommands = "cli_slash_commands_v1"

const SessionSteer = "session_steer_v1"

func init() { Announced = append(Announced, SlashCommands, SessionSteer) }
