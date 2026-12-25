package assistantrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// ClaudeInput constructs the structured input in the runtime's prompt order.
func ClaudeInput(prefix, text string, images []proto.Image, selected []assistantskills.Entry, midTurn, interject bool) Input {
	content := []map[string]any{}
	if prefix != "" {
		content = append(content, map[string]any{"type": "text", "text": prefix})
	}
	if len(selected) > 0 {
		skills := make([]prompts.AssistantSelectedSkill, len(selected))
		for i, e := range selected {
			skills[i] = prompts.AssistantSelectedSkill{Name: e.Name, Path: e.Path, Ref: e.ID}
		}
		content = append(content, map[string]any{"type": "text", "text": prompts.RenderAssistantSelectedSkills(skills)})
	}
	if midTurn {
		content = append(content, map[string]any{"type": "text", "text": prompts.RenderInterject(prompts.Interject{Background: interject})})
	}
	for _, img := range images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.Mime, "data": img.Data}})
	}
	if strings.TrimSpace(text) != "" || len(images) == 0 {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	return Input{Text: text, Images: images, Content: content}
}

// ClaudeDelivery is a conversation's reserved process and the operations needed while delivering an input.
type ClaudeDelivery interface {
	CheckAdmission(context.Context) error
	Born() time.Time
	SyncModes(context.Context) error
	BeginInput(context.Context) (wasBusy bool)
	WriteInput(Input, bool) error
	AwaitStart(time.Duration) (ready bool, err error)
	StartFailure() error
	MissingCommand() bool
	StartRefusal(error) error
	Stop()
	Restart(context.Context) error
	PublishModes()
	BackgroundForeground()
	Mark(phase string, ok bool)
	LogRetry(error, int, time.Duration)
}

type DeliveryOptions struct {
	Fresh, HasInput, Interject bool
	StartWait, RetryDelay      time.Duration
	Retries                    int
	Now                        func() time.Time
	After                      func(time.Duration) <-chan time.Time
}

// DeliverClaude confirms settings before delivery. It retries the startup failures that prove no input ran.
func DeliverClaude(ctx context.Context, process ClaudeDelivery, opts DeliveryOptions, input Input) error {
	started := opts.Now()
	if born := process.Born(); opts.Fresh && !born.IsZero() {
		started = born
	}
	for attempt := 1; ; attempt++ {
		if err := process.CheckAdmission(ctx); err != nil {
			return err
		}
		controlErr := process.SyncModes(ctx)
		if controlErr != nil {
			process.PublishModes()
		}
		process.Mark("preparation_joined", controlErr == nil)
		var unconfirmed *controlUnconfirmed
		if controlErr != nil && (!opts.Fresh || ctx.Err() != nil || !errors.As(controlErr, &unconfirmed)) {
			return controlErr
		}
		if controlErr == nil && !opts.HasInput {
			return nil
		}
		wasBusy := process.BeginInput(ctx)
		if err := process.CheckAdmission(ctx); err != nil {
			return err
		}
		var timeout *ControlTimeoutError
		retryControl := errors.As(controlErr, &timeout)
		err := controlErr
		if err == nil {
			err = process.WriteInput(input, wasBusy)
			process.Mark("input_written", err == nil)
		}
		switch {
		case err != nil && !opts.Fresh:
			process.Stop()
			process.PublishModes()
			return fmt.Errorf("send to claude: %w", err)
		case err != nil && !retryControl:
			err = process.StartFailure()
		case err != nil:
			err = fmt.Errorf("%s: %w", i18n.T(i18n.Default, "node-assistant-start.not_delivered"), err)
		case opts.Fresh:
			var ready bool
			ready, err = process.AwaitStart(opts.StartWait)
			switch {
			case err != nil:
				process.Mark("start_failed", false)
			case ready:
				process.Mark("process_ready", true)
			default:
				process.Mark("start_wait_elapsed", true)
			}
		}
		if err == nil {
			if opts.Interject {
				process.BackgroundForeground()
			}
			return nil
		}
		process.Mark("start_attempt_failed", false)
		process.Stop()
		if (!process.MissingCommand() && !retryControl) || attempt > opts.Retries {
			process.Mark("start_failed", false)
			if retryControl {
				message := i18n.T(i18n.Default, "node-assistant-start.attempts_exhausted", i18n.Args{
					"attempts": attempt, "wait": opts.Now().Sub(started).Round(100 * time.Millisecond).String(), "reason": err.Error(),
				})
				return controlRefusal(message)
			}
			return process.StartRefusal(err)
		}
		process.LogRetry(err, attempt, opts.RetryDelay)
		select {
		case <-ctx.Done():
			return process.StartRefusal(err)
		case <-opts.After(opts.RetryDelay):
		}
		if err := process.Restart(ctx); err != nil {
			return err
		}
	}
}

type controlUnconfirmed struct {
	error
	cause error
}

func (e *controlUnconfirmed) Unwrap() []error { return []error{e.error, e.cause} }

// UnconfirmedControl wraps a transport failure in the stable control error.
func UnconfirmedControl(cause error) error {
	message := i18n.T(i18n.Default, "node-assistant-start.stopped_by_node", i18n.Args{"reason": cause.Error()})
	return &controlUnconfirmed{error: controlRefusal(message), cause: cause}
}

func controlRefusal(message string) error {
	return &rpc.Error{Code: "assistant_control_failed", Message: message, Data: json.RawMessage(`{"delivered":"none"}`)}
}
