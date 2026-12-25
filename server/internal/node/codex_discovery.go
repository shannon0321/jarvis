package node

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
)

type codexProcess struct {
	pid            int
	home, endpoint string
	pane           string
	// herdrSession is the herdr session pane is in ("" the default server; herdr.EnvSession): the registry writes the
	// pane as the herdr host does (node herdrPaneIn).
	herdrSession string
}

func codexProcessArgs(pid int, args []string, env string) (codexProcess, bool) {
	ad, ok := external.ProcessArguments(args, env)
	if !ok {
		return codexProcess{}, false
	}
	return codexProcess{pid: pid, home: ad.Home, endpoint: ad.Endpoint, pane: ad.Pane, herdrSession: ad.HerdrSession}, true
}

func scanCodexProcesses() []codexProcess {
	out, _ := scanCodexProcessesChecked()
	return out
}

// scanCodexProcessesChecked is scanCodexProcesses, and whether the processes could be listed and read: a resume
// (codex_resume.go) must not take "could not tell" for "no Codex holds it". Windows reads its process table
// (scanCodexProcessesOS).
func scanCodexProcessesChecked() ([]codexProcess, bool) {
	if runtime.GOOS == "windows" {
		return scanCodexProcessesOS()
	}
	var out []codexProcess
	ok := true
	if runtime.GOOS == "linux" {
		// The shared walk of this user's /proc entries (userProcesses), as macOS's ps -U below.
		procs := userProcesses()
		for _, pid := range slices.Sorted(maps.Keys(procs)) {
			args := procs[pid]
			// Read no environments of unrelated processes.
			if _, ok := codexProcessArgs(pid, args, ""); !ok {
				continue
			}
			env, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			if err != nil {
				if !os.IsNotExist(err) { // exited since the walk is fine; unreadable is not
					ok = false
				}
				continue
			}
			if p, ok := codexProcessArgs(pid, args, string(env)); ok {
				out = append(out, p)
			}
		}
		return out, ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "ps", "-E", "-ww", "-o", "pid=,command=", "-U", strconv.Itoa(os.Getuid())).Output()
	if err != nil {
		return nil, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		if p, ok := codexProcessArgs(pid, fields[1:], line); ok {
			out = append(out, p)
		}
	}
	return out, ok
}
