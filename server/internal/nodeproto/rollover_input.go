package nodeproto

// RolloverInput means assistant.send admits a rollover request only between turns.
const RolloverInput = "rollover_input_v1"

func init() { Announced = append(Announced, RolloverInput) }
