package assistant

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// codedStartRefusal is err's code and text details when it is a coded refusal the hub words itself (apierr.Sentence): a
// failed task's error_code and error_args. Stalled starts also keep their code, with the node's existing message.
func codedStartRefusal(err error) (string, map[string]string) {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.CodeAgentStartStalled && apierr.Sentence(i18n.Default, re.Code, nil) == "" {
		return "", nil
	}
	var data map[string]any
	_ = json.Unmarshal(re.Data, &data)
	args := map[string]string{}
	for k, v := range data {
		if str, ok := v.(string); ok && k != "delivered" {
			args[k] = str
		}
	}
	if len(args) == 0 {
		args = nil
	}
	return re.Code, args
}

// startFailureText is why an agent did not start on machine, for the task it was for: the hub's sentence in the
// user's language for a coded refusal (a launcher the new terminal tab cannot run, #1642), else err's own text.
func (s *Service) startFailureText(ctx context.Context, machine string, err error) string {
	code, args := codedStartRefusal(err)
	if code == "" {
		if text := s.linkFailureText(ctx, machine, err); text != "" { // machine busy or link down (#7511)
			return text
		}
		if told, ok := errors.AsType[ownerfence.Refused](err); ok { // its own text is for a model
			return i18n.T(s.lang(ctx), "assistant-tasks.agent_told_since", i18n.Args{"text": clip(oneLine(told.Input.Text), 80)})
		}
		return err.Error()
	}
	return fleettext.StartErrorText(s.lang(ctx), s.machineName(machine), proto.Session{StartError: err.Error(), StartErrorCode: code, StartErrorArgs: args})
}

func sessionStartErr(sess proto.Session) error { return models.SessionStartError(sess) }
