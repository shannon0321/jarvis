package nodecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/residentlock"
)

func retireResident(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("node --retire requires a service change command")
	}
	return residentlock.Retire(ctx, node.AttachSocketPath(), func() error {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	})
}

func printResidentVersion(ctx context.Context, out io.Writer) error {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := nodeclient.Dial(probe, nodeclient.Request{Kind: "ping"})
	if err != nil {
		return err
	}
	var reply struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return err
	}
	if !reply.OK || reply.Version == "" {
		return errors.New("resident did not report a serving version")
	}
	_, err = fmt.Fprintln(out, reply.Version)
	return err
}
