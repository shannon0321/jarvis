package harness

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// SessionOpenTimeout is the native session handshake budget. The host must
// allow the driver time to report its result after that budget is spent.
const SessionOpenTimeout = 2 * time.Minute

// A launcher can fail for a moment: an update replaces the CLI, or a check it
// makes before running it is refused. The headless chat starts its own again by
// the same rule (node/assistant_start.go).
const (
	// EarlyExitWindow covers short failures such as a CLI being replaced during an update.
	// It limits retries after an exit, never the time a live process has to answer.
	EarlyExitWindow  = 8 * time.Second
	LaunchRetries    = 3
	LaunchRetryDelay = 2 * time.Second
)

// ErrOpenTimeout is the cause a launch's context ends with once
// SessionOpenTimeout is spent.
var ErrOpenTimeout = errors.New("the native session handshake took too long")

// FailedLaunch is a launch whose process ended before its CLI's first frame.
// Detail is Persona's own account of the process, for the log. Err is what the
// start fails with unless the launch is made again.
type FailedLaunch struct {
	Detail string
	Err    error
}

func (f *FailedLaunch) Error() string { return f.Err.Error() }
func (f *FailedLaunch) Unwrap() error { return f.Err }

// Launch runs open, which starts a launcher and returns once its CLI has given a
// frame. A driver writes an input only after that, so a FailedLaunch read none
// and open runs again after LaunchRetryDelay, LaunchRetries times at most and
// within SessionOpenTimeout. Any other outcome stands.
func Launch(ctx context.Context, logf func(string, ...any), cli, session, launcher string, open func(context.Context) error) error {
	ctx, cancel := context.WithTimeoutCause(ctx, SessionOpenTimeout, ErrOpenTimeout)
	defer cancel()
	log := func(format string, args ...any) {
		logf("%s: launcher %q of session_id=%q "+format, append([]any{cli, launcher, session}, args...)...)
	}
	for launches := 1; ; launches++ {
		err := open(ctx)
		var failed *FailedLaunch
		if !errors.As(err, &failed) {
			if err != nil && context.Cause(ctx) == ErrOpenTimeout {
				log("did not open the session within %s and was ended", SessionOpenTimeout)
			}
			return err
		}
		if launches <= LaunchRetries {
			log("ended before the CLI's first frame, starting it again in %s (%d of %d): %s", LaunchRetryDelay, launches, LaunchRetries, failed.Detail)
			select {
			case <-time.After(LaunchRetryDelay):
				continue
			case <-ctx.Done():
			}
		}
		log("ended before the CLI's first frame, %d times: %s", launches, failed.Detail)
		return failed.Err
	}
}

// LaunchFailed refuses a start whose launcher ended before its CLI took an
// input. detail is Persona's own account of the process. What a launcher prints
// can hold credentials or a request's text and never belongs here.
func LaunchFailed(launcher, detail string) error {
	data, _ := json.Marshal(map[string]string{"delivered": "none", "launcher": launcher, "detail": detail})
	return &rpc.Error{Code: proto.CodeLaunchFailed, Data: data,
		Message: i18n.T(i18n.Default, "rpc-errors.launch_failed", i18n.Args{"launcher": launcher, "detail": detail})}
}

// LaunchTimedOut refuses a start whose launcher neither ended nor showed its CLI
// within SessionOpenTimeout.
func LaunchTimedOut(launcher string) error {
	return &rpc.Error{Code: proto.CodeAgentStartStalled, Data: json.RawMessage(`{"delivered":"none"}`),
		Message: i18n.T(i18n.Default, "rpc-errors.launch_timed_out", i18n.Args{"launcher": launcher, "seconds": int(SessionOpenTimeout.Seconds())})}
}

// PositionalCommand is a launcher's command line with the session to resume and the first message as its arguments.
func PositionalCommand(launcher, resume, prompt string, quote, argument func(string) string) string {
	if resume != "" {
		launcher += " resume " + quote(resume)
	}
	if prompt != "" {
		launcher += " " + quote(argument(prompt))
	}
	return launcher
}
