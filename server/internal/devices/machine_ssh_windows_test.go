package devices

func (g *fakeSSHGroup) processes() sshProcesses {
	const proxyPID = sshPID + 1
	return sshProcesses{
		kill: func(pid int) error {
			switch pid {
			case sshPID:
				g.parent = false
			case proxyPID:
				g.proxy = false
			}
			return nil
		},
		descendants: func(pid int) ([]int, error) {
			if pid == sshPID && g.proxy {
				return []int{proxyPID}, nil
			}
			return nil, nil
		},
	}
}
