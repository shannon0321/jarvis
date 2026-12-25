//go:build linux || darwin

package nodeproto

func init() { Announced = append(Announced, InstructionSync) }
