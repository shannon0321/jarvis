package devices

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/shannon0321/jarvis/server/internal/osproc"
	"golang.org/x/sys/windows"
)

type sshProcesses struct {
	kill        func(int) error
	descendants func(int) ([]int, error)
}

func systemSSHProcesses() sshProcesses {
	return sshProcesses{kill: osproc.Kill, descendants: sshDescendants}
}

// stop also works after ssh exited, when taskkill /T can no longer find its descendants from the root.
// Parent ids remain in the Windows process snapshot, so kill ssh first and then walk what it left behind. Repeating
// the snapshot catches a descendant forked during the first pass.
func (p sshProcesses) stop(pid int) error {
	if err := p.kill(pid); err != nil {
		return err
	}
	for round := 0; ; round++ {
		descendants, err := p.descendants(pid)
		if err != nil {
			return err
		}
		if len(descendants) == 0 {
			return nil
		}
		if round == 5 {
			return fmt.Errorf("ssh descendants of process %d are still running", pid)
		}
		for _, child := range descendants {
			if err := p.kill(child); err != nil {
				return err
			}
		}
	}
}

// sweep checks once more after Wait, including any child created while cancellation was in progress.
func (p sshProcesses) sweep(pid int) {
	_ = p.stop(pid)
}

func sshDescendants(root int) ([]int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	children := map[int][]int{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		pid, parent := int(e.ProcessID), int(e.ParentProcessID)
		if pid != root {
			children[parent] = append(children[parent], pid)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	seen := map[int]bool{root: true}
	var descendants []int
	var visit func(int)
	visit = func(parent int) {
		for _, pid := range children[parent] {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			visit(pid)
			descendants = append(descendants, pid) // descendants before their parent
		}
	}
	visit(root)
	return descendants, nil
}
