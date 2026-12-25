package schedule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type RoutineCheck struct {
	proto.RoutineCheckParams
	OnError string `json:"on_error,omitempty"`
}

func parseRoutineCheck(raw json.RawMessage) (*RoutineCheck, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	check := &RoutineCheck{RoutineCheckParams: proto.RoutineCheckParams{Timeout: proto.RoutineCheckDefaultTimeout}}
	if err := json.Unmarshal(raw, check); err != nil {
		return nil, err
	}
	if strings.TrimSpace(check.Command) == "" || len(check.Command) > proto.RoutineCheckMaxCommand ||
		strings.ContainsRune(check.Command, 0) {
		return nil, errors.New("run_if.command must be non-empty and at most 4096 bytes")
	}
	if check.Timeout < 1 || check.Timeout > proto.RoutineCheckMaxTimeout {
		return nil, fmt.Errorf("run_if.timeout_s must be between 1 and %d", proto.RoutineCheckMaxTimeout)
	}
	switch check.OnError {
	case "", "run", "skip":
		return check, nil
	default:
		return nil, errors.New("run_if.on_error must be run or skip")
	}
}

// CheckRoutine returns the log entry and whether the scheduled run should be skipped.
func (s *Domain) CheckRoutine(ctx context.Context, t Task) (string, bool) {
	machine := t.ExecutionMachineID
	if machine == "" && t.AgentTarget != nil {
		machine = t.AgentTarget.MachineID
	}
	if machine == "" {
		machine = t.RunMachineID
	}
	if machine == "" {
		machine = s.deps.Conversations.HomeMachine(ctx)
		if t.SessionID != "" {
			machine = t.MachineID
		}
	}
	l := s.deps.Language(ctx)
	cctx, cancel := context.WithTimeout(ctx, time.Duration(t.RunIf.Timeout+3)*time.Second)
	defer cancel()
	result, err := s.deps.Dispatch.RoutineCheck(cctx, machine, t.RunIf.RoutineCheckParams)
	if err == nil {
		switch result.ExitCode {
		case 0:
			return "", false
		case 1:
			if result.Reason != "" {
				return result.Reason, true
			}
			return i18n.T(l, "assistant-schedule.run_if_skipped"), true
		default:
			err = fmt.Errorf("exit %d", result.ExitCode)
			if result.Reason != "" {
				err = fmt.Errorf("%w: %s", err, result.Reason)
			}
		}
	}
	return i18n.T(l, "assistant-schedule.run_if_failed", i18n.Args{"error": err.Error()}), t.RunIf.OnError == "skip"
}
