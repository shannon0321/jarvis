package machine

import (
	"os"
	"slices"
	"testing"
)

func TestProcessKernelArgv(t *testing.T) {
	args, err := ReadProcessArgv(os.Getpid())
	if err != nil || !slices.Equal(args, os.Args) {
		t.Fatalf("kernel arguments differ from the live process: %v", err)
	}
}
