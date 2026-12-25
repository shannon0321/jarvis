package herdr

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// commands is which commands the installed herdr knows, for the binary that was asked. Every client of this process
// runs the same one, and a resident node makes new clients with each connection.
var commands struct {
	mu    sync.Mutex
	bin   string
	info  os.FileInfo
	known map[string]bool
}

// HasCommand reports whether herdr knows a command: `herdr <args> --help` succeeds. The answer is kept for as long as
// the same binary would run. A herdr installed or upgraded later is asked again, and so is one that gave no answer: a
// node that started before herdr was there does not go without terminals until it restarts.
func (c *Client) HasCommand(args ...string) bool {
	bin, info := lookBin(c.Bin)
	if info == nil {
		return false
	}
	name := strings.Join(args, " ")
	commands.mu.Lock()
	defer commands.mu.Unlock()
	if commands.bin != bin || !sameFile(commands.info, info) {
		commands.bin, commands.info, commands.known = bin, info, map[string]bool{}
	}
	if known, asked := commands.known[name]; asked {
		return known
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, bin, append(args, "--help")...).Run()
	var refused *exec.ExitError
	if err == nil || ctx.Err() == nil && errors.As(err, &refused) {
		commands.known[name] = err == nil
	}
	return err == nil
}
