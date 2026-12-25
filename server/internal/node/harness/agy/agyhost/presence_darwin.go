package agyhost

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func presencePID(path string) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-w", "-Fpl", "--", path).Output()
	if err != nil {
		return 0
	}
	var pid int
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "p"); ok {
			pid, _ = strconv.Atoi(value)
		}
		if line == "lw" || line == "lW" || line == "lu" {
			return pid
		}
	}
	return 0
}
