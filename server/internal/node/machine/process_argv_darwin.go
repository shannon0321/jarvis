package machine

import "golang.org/x/sys/unix"

// ReadProcessArgv reads a process's arguments from the kernel, without its environment.
func ReadProcessArgv(pid int) ([]string, error) {
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, err
	}
	return darwinArgv(data)
}
