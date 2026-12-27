package conditions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/conditioneval"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/remoteimage"
)

const MaxBody = 128 << 10

func (p Probe) SessionEvent() bool { return p.Kind == "event" && p.Subject == "session_id" }

// SessionSample keeps the reported status and matches turn completion independently of whether it was seen.
func SessionSample(row proto.Session, target string) proto.ConditionSample {
	status := row.Status
	switch {
	case row.Archived:
		status = "archived"
	case status == proto.StatusBlocked || row.PendingInteractions > 0:
		status = proto.StatusBlocked
	case row.Starting:
		status = proto.StatusWorking
	}
	match := status == target
	switch target {
	case proto.StatusIdle:
		match = status == proto.StatusDone || status == proto.StatusIdle
	case "finished":
		match = status == proto.StatusDone || status == proto.StatusIdle ||
			status == proto.StatusOffline || status == proto.StatusInterrupted || status == "archived"
	case "ended":
		match = status == proto.StatusOffline || status == proto.StatusInterrupted || status == "archived"
	}
	return proto.ConditionSample{State: status, Matched: match}
}

// Validate checks a session's probe. Per-watch arguments are the manager's own (ValidateStream): a session selects a
// configured command and cannot extend it.
func Validate(p Probe, timeout time.Duration) error {
	if len(p.Args) > 0 {
		return errors.New("probe arguments are not accepted")
	}
	return validateProbe(p, timeout)
}

func validateProbe(p Probe, timeout time.Duration) error {
	if timeout < time.Second || timeout > maxLifetime {
		return errors.New("watch timeout must be between one second and seven days")
	}
	if len(p.Pattern) > 512 || len(p.Pointer) > 512 || len(p.Equals) > 4096 {
		return errors.New("watch assertion is too large")
	}
	if len(p.Equals) != 0 && !json.Valid(p.Equals) {
		return errors.New("equals_json must contain a JSON value")
	}
	if p.Pointer != "" && !strings.HasPrefix(p.Pointer, "/") {
		return errors.New("json_pointer must start with a slash")
	}
	if p.Pattern != "" {
		if _, err := regexp.Compile(p.Pattern); err != nil {
			return errors.New("invalid probe regular expression")
		}
	}
	switch p.Kind {
	case "command":
		if len(p.Command) == 0 || len(p.Command) > 128 {
			return errors.New("command must name a probe configured by the node owner")
		}
	case "http":
		if p.Method != "" && p.Method != http.MethodGet && p.Method != http.MethodHead {
			return errors.New("HTTP probes support GET and HEAD")
		}
		if p.Status != 0 && (p.Status < 100 || p.Status > 599) || p.Method == http.MethodHead && len(p.Equals) != 0 {
			return errors.New("invalid HTTP assertion")
		}
		if _, err := remoteimage.CheckURL(p.URL); err != nil {
			return err
		}
	case "webhook":
		// The callback uses its request body when a JSON assertion is present.
	case "process":
		if p.PID <= 0 {
			return errors.New("process probe requires a positive PID")
		}
	case "file":
		if p.Path == "" || len(p.Path) > 4096 {
			return errors.New("file probe requires a workspace path")
		}
		switch p.Action {
		case "exists", "mtime":
		case "log":
			if p.Pattern == "" {
				return errors.New("log probe requires a regular expression")
			}
		default:
			return errors.New("file action must be exists, mtime or log")
		}
	case "event":
		switch p.Subject {
		case "todo_id", "session_id", "lease_id":
		default:
			return errors.New("event subject must be todo_id, session_id or lease_id")
		}
		if p.ID == "" || p.Target == "" || len(p.ID) > 512 || len(p.Target) > 128 {
			return errors.New("event probe requires a subject_id and target state")
		}
	default:
		return errors.New("unknown probe kind")
	}
	return nil
}

func publicHTTP() *http.Client {
	return &http.Client{
		Transport:     remoteimage.New(remoteimage.Options{}).PublicTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func observeHTTP(ctx context.Context, client *http.Client, p Probe) (proto.ConditionSample, error) {
	method := p.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, p.URL, nil)
	if err != nil {
		return proto.ConditionSample{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return proto.ConditionSample{}, err
	}
	defer resp.Body.Close()
	result := proto.ConditionSample{State: strconv.Itoa(resp.StatusCode), Matched: resp.StatusCode == p.Status}
	if p.Status == 0 {
		result.Matched = resp.StatusCode >= 200 && resp.StatusCode < 300
	}
	if method == http.MethodHead || p.Pointer == "" && len(p.Equals) == 0 {
		return result, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil || len(data) > MaxBody {
		return proto.ConditionSample{}, errors.New("HTTP probe response unavailable or too large")
	}
	sample := SampleJSON(result.State, data, p.Pointer, p.Equals)
	sample.Matched = result.Matched && sample.Matched
	return sample, nil
}

func SampleJSON(state string, body []byte, pointer string, expected json.RawMessage) proto.ConditionSample {
	out := proto.ConditionSample{State: state, Matched: true}
	if pointer != "" || len(expected) != 0 {
		out.Value, out.Matched = conditioneval.JSON(body, pointer, expected)
	}
	return out
}
