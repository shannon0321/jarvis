package inputdelivery

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RequestFields keeps the members outside a projection in wire order, including
// repeated names. Each projection declares just the fields it owns so the JSON
// decoder matches the same spellings as the node, even for untrusted values.
type RequestFields struct {
	Other jsontext.Value `json:",embed"`
}

type ownerParams[T any] struct {
	RequestFields
	Owner T `json:"owner_input,omitempty"`
}

// OwnerInputParams rebuilds owner_input on session.send from the Hub's verified full-device provenance.
func OwnerInputParams(p devicewire.NodeCall, params json.RawMessage) (json.RawMessage, error) {
	return RewriteOwnerInput(params, TrustedHumanInput(p))
}

func TrustedHumanInput(p devicewire.NodeCall) bool {
	if p.Submission == nil || p.Submission.ID == "" || p.Caller == nil {
		return false
	}
	return p.Submission.Kind == "human_input" && p.Caller.Kind == "device"
}

type ownerControlKey struct{}

func WithOwnerControl(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, ownerControlKey{}, method)
}

var ErrReservedOwnerControl = errors.New("owner control is reserved for the devices manager")

func ReservedOwnerControl(method string) bool {
	return method == nodeproto.OwnerInterrupt || method == nodeproto.OwnerCardAnswer || method == nodeproto.SourceSend
}

// OwnerControlMethod uses a distinct RPC with newer nodes. A new node cannot mistake parameters
// passed through an older manager for owner authorization.
func OwnerControlMethod(ctx context.Context, method string) string {
	authorized, _ := ctx.Value(ownerControlKey{}).(string)
	if authorized == method {
		switch method {
		case "session.interrupt":
			return nodeproto.OwnerInterrupt
		case "codex.answer":
			return nodeproto.OwnerCardAnswer
		}
	}
	return method
}

func CarriesOwnerInput(method string) bool {
	return method == "session.send" || method == "session.send_once" || method == "session.interrupt" || method == "codex.answer" ||
		method == "assistant.send" || method == proto.MethodSessionSteer || devicewire.IsSessionStart(method)
}

func RewriteOwnerInput(params json.RawMessage, owner bool) (json.RawMessage, error) {
	var in ownerParams[json.RawMessage]
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, err
	}
	if !owner && in.Owner == nil {
		return params, nil
	}
	return json.Marshal(ownerParams[bool]{in.RequestFields, owner})
}

type sourceParams[T any] struct {
	RequestFields
	Permission T               `json:"source_permission,omitempty"`
	FromMode   json.RawMessage `json:"from_mode,omitempty"`
}

// RewriteSourcePermission removes every spelling encoding/json could decode as
// authority. Only a process-local trusted context may replace the source proof.
func RewriteSourcePermission(params json.RawMessage, proof proto.SourcePermission) (json.RawMessage, error) {
	var in sourceParams[json.RawMessage]
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, err
	}
	out := sourceParams[*proto.SourcePermission]{RequestFields: in.RequestFields}
	if proof.Valid() {
		out.Permission = &proof
	} else if in.Permission == nil && in.FromMode == nil {
		return params, nil
	}
	return json.Marshal(out)
}
