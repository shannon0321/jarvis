package node

import "github.com/shannon0321/jarvis/server/internal/node/machine"

func LoadMachineUID(dir string) (string, error)  { return machine.LoadMachineUID(dir) }
func ResetMachineUID(dir string) (string, error) { return machine.ResetMachineUID(dir) }
